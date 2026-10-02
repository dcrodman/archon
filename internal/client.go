package internal

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"

	"github.com/dcrodman/archon/internal/commands"
	"github.com/dcrodman/archon/internal/data"
	"github.com/dcrodman/archon/internal/debug"
	"github.com/dcrodman/archon/internal/encryption"
)

// Joinable may be either a Game or a Lobby joined by a player.
type Room interface {
	RoomID() uint8
	RoomName() []byte

	AddClient(ctx context.Context, c *Client) error
	RemoveClient(ctx context.Context, c *Client)

	LeaderID() uint8
	Clients() []*Client
}

type ClientConfig struct {
	Magic        uint32 // Must be set to 0x48615467
	CharSelected uint8  // Has a character been selected?
	SlotNum      uint8  // Slot number of selected Character
	Flags        uint16
	Ports        [4]uint16
	Unused       [4]uint32
	Unused2      [2]uint32
}

type PlayerState struct {
	// Mutex guards access to all fields and must be held while making any reads or
	// writes, including to any sub-fields of Character.
	sync.Mutex
	// Character is a reference to the character selected during the login process.
	Character *commands.CharacterData
	// Joinable is the Lobby or Game the player is currently in.
	Room Room
	// LobbySlotID is the position in the the lobby or game.
	LobbySlotID uint8
}

// Client represents a user connected through a PSOBB game client.
type Client struct {
	connection *net.TCPConn
	// transmitLock must be held when using connection to send commands
	// to prevent the packets from being interleaved and corrupted.
	transmitLock sync.Mutex

	IPAddr string
	Port   string

	// Cipher implementation responsible for packet encryption on the connection.
	CryptoSession encryption.CryptoSession

	// Account associated with the player.
	Account *data.Account

	// ClientConfig contains the various portions of client state to represent
	// the client's progression through the login process.
	Config ClientConfig
	// LoginPhase is stored from the login packet (93) and indicates which connection
	// the client has initiated.
	LoginPhase commands.LoginPhase

	// State contains data about a player that may be accessed by other player
	// goroutines and thus needs to be synchronized.
	State *PlayerState

	// The following fields are server-specific and mainly used as a place to store
	// client-specific information without needing a separate structure.

	// Patch server only; file list for tracking which files need updating.
	FilesToUpdate map[uint32]*PatchEntry
	// Character server only; cached guildcard data for sending in chunked transfer.
	GuildcardData []byte
}

func NewClient(connection *net.TCPConn) *Client {
	addr := strings.Split(connection.RemoteAddr().String(), ":")

	return &Client{
		connection: connection,
		IPAddr:     addr[0],
		Port:       addr[1],
		State:      &PlayerState{},
	}
}

func (c *Client) String() string {
	return c.IPAddr + ":" + c.Port
}

// CurrentRoom is a convenience function for retrieving the Room the client is currently
// in (i.e. the Lobby or Game).
func (c *Client) CurrentRoom() Room {
	c.State.Lock()
	defer c.State.Unlock()
	return c.State.Room
}

// UpdateRoom updates the Client's current room assignment and slot ID,
// returning the previous slot ID.
func (c *Client) UpdateRoom(r Room, slotID uint8) uint8 {
	c.State.Lock()
	defer c.State.Unlock()

	currentID := c.State.LobbySlotID
	c.State.LobbySlotID = slotID
	c.State.Room = r

	return currentID
}

// Read consumes the available bytes directly the client's TCP connection.
func (c *Client) Read(b []byte) (int, error) {
	return c.connection.Read(b)
}

// SendRaw writes all data contained in the slice to the client
// as-is (e.g. without encrypting it first).
func (c *Client) SendRaw(ctx context.Context, packet interface{}) error {
	bytes, size := MarshalStruct(packet)

	if Config.Debugging.PacketLoggingEnabled {
		debug.PrintPacket(ctx, debug.PrintPacketParams{
			Writer:        bufio.NewWriter(os.Stdout),
			ClientAddr:    c.String(),
			ClientCommand: false,
			Data:          bytes,
		})
	}

	c.transmitLock.Lock()
	defer c.transmitLock.Unlock()

	return c.transmit(bytes, int(size))
}

// Send converts a packet struct to bytes and encrypts it before  using the
// server's session key before sending the data to the client.
func (c *Client) Send(ctx context.Context, packet interface{}) error {
	data, size := MarshalStruct(packet)

	// PSOBB clients will reject packets with header lengths that are not multiples of 4.
	// Additionally, because the encryption protocol is a block cipher the total length
	// of the packet must also be divisible by the block size. This additional padding
	// does not need to be reflected in the header.
	for size%commands.PCHeaderSize != 0 {
		size++
		data = append(data, 0)
	}
	for len(data)%int(c.CryptoSession.BlockSize()) != 0 {
		data = append(data, 0)
	}
	binary.LittleEndian.PutUint16(data, uint16(size))

	if Config.Debugging.PacketLoggingEnabled {
		debug.PrintPacket(ctx, debug.PrintPacketParams{
			Writer:        bufio.NewWriter(os.Stdout),
			ClientAddr:    c.String(),
			ClientCommand: false,
			Data:          data,
		})
	}

	c.transmitLock.Lock()
	defer c.transmitLock.Unlock()

	c.CryptoSession.Encrypt(data, uint32(len(data)))
	return c.transmit(data, len(data))
}

// transmit writes the contents of data to the TCP connection until the number
// of bytes written >= length.
func (c *Client) transmit(data []byte, length int) error {
	// TODO: Ought to wire up a cancel here, though it's a bit tricky.
	bytesSent := 0
	for bytesSent < length {
		b, err := c.connection.Write(data[:length])
		if err != nil {
			return fmt.Errorf("error sending to client %v: %s", c.IPAddr, err.Error())
		}
		bytesSent += b
	}
	return nil
}

// Close the TCP connection.
func (c *Client) Close() error {
	return c.connection.Close()
}
