package internal

import (
	"context"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"

	"github.com/dcrodman/archon/internal/commands"
	"github.com/dcrodman/archon/internal/encryption"
	"golang.org/x/sync/errgroup"
)

const (
	// PatchDirectory is the (relative) directory in which to look for patch files.
	PatchDirectory = "patches"

	// MaxPatchFileChunkSize is the maximum number of bytes we can send of a file at a time.
	MaxPatchFileChunkSize = 24576
)

// File names that should be ignored when searching for patch files.
var PatchPathsToSkip = map[string]bool{
	".":         true,
	"..":        true,
	".DS_Store": true,
	".rid":      true,
	"GameGuard": true,
}

// PatchServer is responsible for exchanging file metadata with game clients
// in order to determine whether or not the client's files match the known patch
// files. If any of the patch file checksums do not equal the checksums of their
// corresponding client files (or do not exist), this server allows the client to
// download the correct file contents and forces a restart.
type PatchServer struct {
	// Root of the patches directory, which acts as the starting point for all
	// files to compare against.
	rootPatchEntry *PatchEntry
	// Clients use indexes instead of filenames in the FileStatus responses, so we cache
	// those indexes to avoid having to traverse the entire tree every time.
	patchIndex     map[uint32]*PatchEntry
	nextPatchIndex uint32
}

func (s PatchServer) Identifier() string {
	return "PATCH:DATA"
}

// Init loads all of the patch files from the configured directory.
func (s *PatchServer) Init(ctx context.Context) error {
	patchDir := Config.QualifiedPath(PatchDirectory)
	if _, err := os.Stat(patchDir); os.IsNotExist(err) {
		return fmt.Errorf("error loading patch files: directory does not exist: %s", patchDir)
	}
	Logger.Infof("loading patch files from %s", patchDir)

	s.rootPatchEntry = &PatchEntry{
		Filename:   ".",
		ServerPath: patchDir,
		ClientPath: "./",
	}
	s.patchIndex = make(map[uint32]*PatchEntry)

	if err := s.readPatchTree(s.rootPatchEntry); err != nil {
		return err
	}
	if err := s.readPatchMetadata(s.rootPatchEntry); err != nil {
		return err
	}
	return nil
}

// PatchEntry represents a file or directory that will be checked against a client's local files.
type PatchEntry struct {
	Filename   string
	ServerPath string
	// Path relative to the base of the patches directory, which is also
	// the path the game client will use relative to its executable.
	ClientPath string

	Index    uint32
	Checksum uint32
	Size     uint32

	IsDir    bool
	Children []*PatchEntry
}

// readPatchTree builds the list of patch files present in the patch directory to sync with
// the client. Files in the patch directory mirror the expected file structure on the client
// side and in order to tell the client which files to check the server must instruct it to
// check files relative to the game's executable.
func (s *PatchServer) readPatchTree(entry *PatchEntry) error {
	dirEntries, err := os.ReadDir(entry.ServerPath)
	if err != nil {
		return fmt.Errorf("reading directory %v: %w", entry.ServerPath, err)
	}
	for _, dirEntry := range dirEntries {
		filePath := dirEntry.Name()
		if _, ok := PatchPathsToSkip[filePath]; ok {
			continue
		}

		childEntry := &PatchEntry{
			Filename:   filePath,
			ServerPath: filepath.Join(entry.ServerPath, filePath),
			ClientPath: filepath.Join(entry.ClientPath, filePath),
			IsDir:      dirEntry.IsDir(),
		}
		entry.Children = append(entry.Children, childEntry)

		if dirEntry.IsDir() {
			if err := s.readPatchTree(childEntry); err != nil {
				return err
			}
		} else {
			childEntry.Index = s.nextPatchIndex
			s.patchIndex[childEntry.Index] = childEntry
			s.nextPatchIndex++
		}
	}
	return nil
}

// readPatchMetadata reads the actual contents of the files and populates additional metadata. This
// is done concurrently since there could be a lot of them and we don't want startup to take forever.
func (s *PatchServer) readPatchMetadata(rootEntry *PatchEntry) error {
	var (
		entries = []*PatchEntry{rootEntry}
		entry   *PatchEntry
		errWg   errgroup.Group
	)
	errWg.SetLimit(50)
	// Do this breadth-first instead of depth-first for simplicity.
	for len(entries) > 0 {
		entry, entries = entries[0], entries[1:]
		for _, childEntry := range entry.Children {
			if childEntry.IsDir {
				entries = append(entries, childEntry)
				continue
			}
			errWg.Go(func() error {
				data, err := os.ReadFile(childEntry.ServerPath)
				if err != nil {
					return fmt.Errorf("reading patch file %v: %v", childEntry.ServerPath, err)
				}

				childEntry.Size = uint32(len(data))
				childEntry.Checksum = crc32.ChecksumIEEE(data)
				return nil
			})
		}
	}
	return errWg.Wait()
}

func (s *PatchServer) Handshake(ctx context.Context, c *Client) error {
	c.CryptoSession = encryption.NewPCCryptoSession()
	c.FilesToUpdate = make(map[uint32]*PatchEntry)

	// Send the welcome command to a client with the copyright message and encryption vectors.
	pkt := commands.PatchWelcome{
		Header: commands.PCHeader{Type: commands.PatchWelcomeType, Size: 0x4C},
	}
	copy(pkt.Copyright[:], PatchCopyright)
	copy(pkt.ServerVector[:], c.CryptoSession.ServerVector())
	copy(pkt.ClientVector[:], c.CryptoSession.ClientVector())

	return c.SendRaw(ctx, pkt)
}

func (s *PatchServer) Handle(ctx context.Context, c *Client, data []byte) error {
	var hdr commands.PCHeader

	UnmarshalStruct(data[:commands.PCHeaderSize], &hdr)

	var err error
	switch hdr.Type {
	case commands.PatchWelcomeType:
		err = SendPatchWelcomeAck(ctx, c)
	case commands.PatchHandshakeType:
		err = s.handlePatchLogin(ctx, c)
	case commands.PatchFileStatusType:
		var fileStatus commands.PatchFileStatus
		UnmarshalStruct(data, &fileStatus)
		err = s.handleFileStatus(c, &fileStatus)
	case commands.PatchClientListDoneType:
		err = s.updateClientFiles(ctx, c)
	default:
		Logger.Infof("received unknown command %02x from %s", hdr.Type, c.IPAddr)
	}
	return err
}

// Once the client has authenticated, send them the list of files to update.
func (s *PatchServer) handlePatchLogin(ctx context.Context, c *Client) error {
	if err := SendPatchDataAck(ctx, c); err != nil {
		return err
	}
	if err := s.sendPatchFileList(ctx, c, s.rootPatchEntry); err != nil {
		return err
	}
	return SendPatchFileListDone(ctx, c)
}

// Acknowledgement sent after the DATA connection handshake.
func SendPatchDataAck(ctx context.Context, c *Client) error {
	return c.Send(ctx, commands.PCHeader{Type: commands.PatchDataAckType, Size: 0x04})
}

// Sends the full set of file check requests to the client.
func (s *PatchServer) sendPatchFileList(ctx context.Context, c *Client, entry *PatchEntry) error {
	if err := SendPatchChangeDir(ctx, c, entry.Filename); err != nil {
		return err
	}

	for _, childEntry := range entry.Children {
		if childEntry.IsDir {
			if err := s.sendPatchFileList(ctx, c, childEntry); err != nil {
				return err
			}
			// Move them back up each time we leave a directory.
			if err := SendPatchDirAbove(ctx, c); err != nil {
				return err
			}
		} else {
			if err := SendPatchCheckFile(ctx, c, childEntry.Index, childEntry.Filename); err != nil {
				return err
			}
		}
	}
	return nil
}

// Tell the client to change to some directory within its file tree.
func SendPatchChangeDir(ctx context.Context, c *Client, dir string) error {
	pkt := commands.ChangeDir{
		Header: commands.PCHeader{Type: commands.PatchChangeDirType},
	}
	copy(pkt.Dirname[:], dir)
	return c.Send(ctx, pkt)
}

// Tell the client to check a file in its current working directory.
func SendPatchCheckFile(ctx context.Context, c *Client, index uint32, filename string) error {
	pkt := commands.PatchCheckFile{
		Header:  commands.PCHeader{Type: commands.PatchCheckFileType},
		PatchID: index,
	}
	copy(pkt.Filename[:], filename)
	return c.Send(ctx, pkt)
}

// Tell the client to change to one directory above.
func SendPatchDirAbove(ctx context.Context, c *Client) error {
	return c.Send(ctx, commands.PCHeader{Type: commands.PatchDirAboveType, Size: 0x04})
}

// Tell the client that we've finished sending the patch list.
func SendPatchFileListDone(ctx context.Context, c *Client) error {
	return c.Send(ctx, commands.PCHeader{Type: commands.PatchFileListDoneType, Size: 0x04})
}

// The client sent us a checksum for one of the patch files. Compare it to what we
// have and add it to the list of files to update if there is any discrepancy.
func (s *PatchServer) handleFileStatus(c *Client, fileStatus *commands.PatchFileStatus) error {
	patchFile := s.patchIndex[fileStatus.PatchID]
	if patchFile == nil {
		return fmt.Errorf("unrecognized file index: %v", fileStatus.PatchID)
	}

	if fileStatus.Checksum != patchFile.Checksum || fileStatus.FileSize != patchFile.Size {
		c.FilesToUpdate[fileStatus.PatchID] = patchFile
	}
	return nil
}

// The client finished sending all of the file check commands. If they have
// any files that need updating, now's the time to do it.
func (s *PatchServer) updateClientFiles(ctx context.Context, c *Client) error {
	var numFiles, totalSize uint32 = 0, 0

	for _, entry := range c.FilesToUpdate {
		numFiles++
		totalSize += entry.Size
	}

	if numFiles > 0 {
		if err := SendPatchStartFileUpdate(ctx, c, numFiles, totalSize); err != nil {
			return err
		}
		if err := traverseAndUpdate(ctx, c, s.rootPatchEntry); err != nil {
			return err
		}
	}

	return SendPatchUpdateComplete(ctx, c)
}

// Recursively traverse our tree of patch files, sending the file data to the client
// when an out of date file is encountered. entry must be a directory.
func traverseAndUpdate(ctx context.Context, c *Client, entry *PatchEntry) error {
	if err := SendPatchChangeDir(ctx, c, entry.Filename); err != nil {
		return err
	}

	for _, childEntry := range entry.Children {
		if childEntry.IsDir {
			if err := traverseAndUpdate(ctx, c, childEntry); err != nil {
				return err
			}
			if err := SendPatchDirAbove(ctx, c); err != nil {
				return err
			}
		} else if _, ok := c.FilesToUpdate[childEntry.Index]; ok {
			if err := updateClientFile(ctx, c, childEntry); err != nil {
				return err
			}
		}
	}
	return nil
}

// Send the total number and cumulative size of files that need updating.
func SendPatchStartFileUpdate(ctx context.Context, c *Client, num, totalSize uint32) error {
	return c.Send(ctx, commands.PatchStartFileUpdate{
		Header:    commands.PCHeader{Type: commands.PatchStartFileUpdateType},
		NumFiles:  num,
		TotalSize: totalSize,
	})
}

func updateClientFile(ctx context.Context, c *Client, entry *PatchEntry) error {
	if err := SendPatchFileHeader(ctx, c, entry); err != nil {
		return err
	}

	file, err := os.Open(entry.ServerPath)
	if err != nil {
		Logger.Error(err.Error())
		return err
	}
	defer file.Close()

	// Divide the file into chunks and send each one.
	var (
		chunks   uint32 = (entry.Size / MaxPatchFileChunkSize)
		chunkBuf        = make([]byte, MaxPatchFileChunkSize)
	)
	if entry.Size%MaxPatchFileChunkSize > 0 {
		chunks++
	}
	for i := range chunks {
		// Note: may need to cache these nChunks so that we don't risk having too many
		// file descriptors open given the dispatcher uses unbounded channels.
		bytes, err := file.ReadAt(chunkBuf, int64(MaxPatchFileChunkSize*i))
		if err != nil && err != io.EOF {
			return err
		}

		checksum := crc32.ChecksumIEEE(chunkBuf[:bytes])
		if err := SendPatchFileChunk(ctx, c, i, checksum, chunkBuf[:bytes]); err != nil {
			return err
		}
	}
	return SendPatchFileComplete(ctx, c)
}

// send the header for a file we're about to update.
func SendPatchFileHeader(ctx context.Context, c *Client, entry *PatchEntry) error {
	pkt := commands.PatchFileHeader{
		Header:   commands.PCHeader{Type: commands.PatchFileHeaderType},
		FileSize: entry.Size,
	}
	copy(pkt.Filename[:], []byte(entry.Filename))

	return c.Send(ctx, pkt)
}

// send a chunk of file data.
func SendPatchFileChunk(ctx context.Context, c *Client, chunk, chksm uint32, chunkData []byte) error {
	if len(chunkData) > MaxPatchFileChunkSize {
		panic(fmt.Sprintf("file chunk size (%v) exceeds maximum (%v)", len(chunkData), MaxPatchFileChunkSize))
	}

	return c.Send(ctx, commands.PatchFileChunk{
		Header:   commands.PCHeader{Type: commands.PatchFileChunkType},
		Chunk:    chunk,
		Checksum: chksm,
		Size:     uint32(len(chunkData)),
		Data:     chunkData,
	})
}

// Finished sending a particular file.
func SendPatchFileComplete(ctx context.Context, c *Client) error {
	return c.Send(ctx, commands.PCHeader{Type: commands.PatchFileCompleteType, Size: 0x04})
}

// We've finished updating files.
func SendPatchUpdateComplete(ctx context.Context, c *Client) error {
	return c.Send(ctx, commands.PCHeader{Type: commands.PatchUpdateCompleteType, Size: 0x04})
}
