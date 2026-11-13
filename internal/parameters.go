package internal

import (
	"fmt"
	"hash/crc32"
	"os"
	"slices"
)

// Directory name (relative to the base server directory) containing the various parameter
// files such as BattleParamEntry*, ItemPMT.prs, etc.
const parametersDirName = "parameters"

var (
	// ParamFileHeaderData is a cached representation of the headers for each of
	// the parameter files expected by the client. See ParameterFileEntry and
	// SendParameterHeader.
	ParamFileHeaderData []byte
	// ParamFileChunkData is a cached representation of all of the parameter file
	// data corresponding to ParamFileHeaderData. See SendParameterChunk.
	ParamFileChunkData = make(map[int][]byte)
)

// Struct for caching the parameter chunk data and header so
// that the param files aren't re-read every time.
type ParameterFileEntry struct {
	Size     uint32
	Checksum uint32
	Offset   uint32
	Filename [0x40]uint8
}

// List of files that the client expects to receive during the character
// server login process.
var requiredClientFiles = []string{
	"BattleParamEntry.dat",
	"BattleParamEntry_on.dat",
	"BattleParamEntry_ep4.dat",
	"BattleParamEntry_ep4_on.dat",
	"BattleParamEntry_lab.dat",
	"BattleParamEntry_lab_on.dat",
	"ItemMagEdit.prs",
	"ItemPMT.prs",
	"PlyLevelTbl.prs",
}

// Additional parameter files that the server requires to function, but are not
// sent directly to the client.
var otherParamFiles = []string{
	"ItemPT.gsl",
	"ItemRT.gsl",
}

// LoadParameterFiles loads the PSOBB parameter files, initializing the data used for
// the EB commands on login and invoking any file-specific handlers.
func LoadParameterFiles() error {
	var (
		offset   = 0
		fileData []byte

		paramFiles = append(requiredClientFiles, otherParamFiles...)
	)
	for _, paramFile := range paramFiles {
		data, err := os.ReadFile(fmt.Sprintf("%s/%s", parametersDirName, paramFile))
		if err != nil {
			return fmt.Errorf("reading parameter file: %w", err)
		}

		if slices.Contains(requiredClientFiles, paramFile) {
			// Build the header data for this file.
			fileSize := len(data)
			entry := &ParameterFileEntry{
				Size:     uint32(fileSize),
				Checksum: crc32.ChecksumIEEE(data),
				Offset:   uint32(offset),
			}
			copy(entry.Filename[:], []uint8(paramFile))

			bytes, _ := MarshalStruct(entry)
			ParamFileHeaderData = append(ParamFileHeaderData, bytes...)

			// Append the contents of the file to the working set of chunk data.
			fileData = append(fileData, data...)
			offset += fileSize
		}

		// Pass the contents of the file off to the appropriate init function if needed.
		switch paramFile {
		case "PlyLevelTbl.prs":
			initLevelTable(data)
		case "ItemPT.gsl":
			initItemPT(data)
		case "ItemRT.gsl":
			initItemRT(data)
		}

		Logger.Infof("loaded %v", paramFile)
	}

	// Offset should at this point be the total size of the files to send;
	// break it all up into chunks for indexing.
	for chunk := 0; offset > 0; offset -= MaxParamDataChunkSize {
		dataOffset := chunk * MaxParamDataChunkSize
		ParamFileChunkData[chunk] = fileData[dataOffset : dataOffset+MaxParamDataChunkSize]
		chunk += 1
	}
	return nil
}
