package internal

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"

	"github.com/dcrodman/archon/internal/commands"
)

const MaxPlayersPerGame = 4

type GameEpisode uint8

const (
	Episode1 GameEpisode = 1
	Episode2 GameEpisode = 2
	// Though there is an episode 3 game, it doesn't apply to BlueBurst and the client
	// always sends a 3 when it means episode 4.
	Episode4 GameEpisode = 3
)

type GameMode uint8

const (
	NormalMode GameMode = iota
	BattleMode
	ChallengeMode
	SoloMode
)

type GameDifficulty uint8

const (
	NormalDifficulty = iota
	Hard
	VeryHard
	Ultimate
)

// ErrGameAbandoned is used to prevent players from joining a game
// that has not yet been cleaned up after all other players have left.
var ErrGameAbandoned = errors.New("all players have left the game")

type Game struct {
	ID uint8

	Name         [32]uint8
	Password     [32]uint8
	Episode      GameEpisode
	Mode         GameMode
	Difficulty   GameDifficulty
	RandomSeed   uint32
	Variations   [16]GameVariations
	SetDataTable SetDataTable

	// Lock must be held when accessing any of the remaining fields.
	sync.Mutex

	// Clients is an array of the clients connected to the Game.
	clients        [MaxPlayersPerGame]*Client
	currentClients int
	// playerBursting indicates whether a player is in the process of joining the game.
	playerBursting bool
	// burstingCond is used to prevent multiple players from joining simultaneously
	// and must be Wait()ed upon until playerBursting is false.
	burstingCond *sync.Cond

	// leaderID is index of the client in the clients array designated as the leader.
	leaderID uint8
	// sectionID is that of the leader corresponding to leaderID.
	sectionID uint8

	inQuest   bool
	abandoned bool
}

// NewGame creates a Game using the contents of a CreateGame command. The returned
// Game is fully initialized and joinable, but does not contain any players and is
// not registered with any ship server.
func NewGame(cmd commands.CreateGame) *Game {
	game := &Game{
		Episode:    GameEpisode(cmd.Episode),
		Difficulty: GameDifficulty(cmd.Difficulty),
		RandomSeed: rand.Uint32(),
	}
	game.burstingCond = sync.NewCond(&game.Mutex)
	copy(game.Name[:], cmd.Name[:])
	copy(game.Password[:], cmd.Password[:])

	switch {
	case cmd.BattleMode == 1:
		game.Mode = BattleMode
	case cmd.ChallengeMode == 1:
		game.Mode = ChallengeMode
	case cmd.SoloMode == 1:
		game.Mode = SoloMode
	}

	// TODO: We'll need to handle quests differently, these only
	// load the free play maps.
	game.SetDataTable = SetDataTableFor(game.Mode, game.Difficulty, game.Episode)
	game.assignVariations()

	return game
}

// assignVariations creates a different game - whether layout or entities.
// The client supports different game versions of different areas. For example,
// Forest1 has one supported layout and 3 or 5 supported variations in terms of
// where boxes/enemies/etc. (i.e. entities) and the player all spawn.
func (g *Game) assignVariations() {
	rs := rand.New(rand.NewPCG(uint64(g.RandomSeed), 0))
	for floor := range len(g.Variations) {
		area := FloorIndexToArea(g.Episode, uint8(floor))

		mv, ok := MaxVariations[area]
		if area == AreaNone || !ok {
			// Not all episodes have 16 areas, so if we hit one that doesn't exist then default to 0s.
			continue
		}
		v := mv.Multiplayer
		if g.Mode == SoloMode {
			v = mv.Solo
		}

		g.Variations[floor].Layout = rs.Int() % v.Layout
		g.Variations[floor].Entities = rs.Int() % v.Entities
	}
}

func (g *Game) RoomID() uint8 {
	return g.ID
}

// RoomName returns the Game's name. Name may be accessed directly above, and this is mainly
// for consistency with the Room interface.
func (g *Game) RoomName() []byte {
	return g.Name[:]
}

func (g *Game) NumPlayers() int {
	g.Lock()
	defer g.Unlock()
	return g.currentClients
}

func (g *Game) IsFull() bool {
	return g.NumPlayers() >= MaxPlayersPerGame
}

func (g *Game) HasPassword() bool {
	return g.Password[0] != 0
}

// AddClient adds a client to a lobby and sends the appropriate lobby join notifications
// to both the player being added and all other players in the lobby. The client's
// LobbyID (i.e. its index/slot in the lobby) is set if they were successfully added,
// otherwise an error is returned if the lobby is full or the client could not be added.
func (g *Game) AddClient(ctx context.Context, c *Client) error {
	g.Lock()
	switch {
	case g.currentClients >= MaxPlayersPerGame:
		g.Unlock()
		return ErrLobbyFull
	case g.abandoned:
		g.Unlock()
		return ErrGameAbandoned
	}

	// Wait until any currently joining players have finished up before proceeding.
	for g.playerBursting {
		g.burstingCond.Wait()
	}
	g.playerBursting = true

	// Now assign the client to the first available slot in the lobby and update its state.
	var lobbySlotID uint8
	for i := range g.clients {
		if g.clients[i] != nil {
			continue
		}
		lobbySlotID = uint8(i)

		g.clients[i] = c
		g.currentClients++
		break
	}
	g.Unlock()

	c.UpdateRoom(g, lobbySlotID)

	// Inform the client of its new lobby assignment.
	if err := SendJoinGame(ctx, g, c, lobbySlotID); err != nil {
		g.Lock()
		g.playerBursting = false
		g.burstingCond.Signal()
		g.Unlock()
		return fmt.Errorf("assigning player to lobby: %v", err)
	}
	// Notify the existing clients in the lobby that a player joined.
	SendRoomJoinNotifications(ctx, g, c, commands.AddPlayerToGame)

	return nil
}

// SendJoinGame sends a joining client the current state of all other players in the game.
func SendJoinGame(ctx context.Context, g *Game, c *Client, lobbySlotID uint8) error {
	joinCmd := &commands.JoinGame{
		Header: commands.BBHeader{
			Type: commands.JoinGameType,
		},
		ClientID:   lobbySlotID,
		DisableUDP: 1,
		Difficulty: uint8(g.Difficulty),
		RandomSeed: g.RandomSeed,
		Episode:    uint8(g.Episode),
	}
	switch g.Mode {
	case BattleMode:
		joinCmd.BattleMode = 1
	case ChallengeMode:
		joinCmd.ChallengeMode = 1
	case SoloMode:
		joinCmd.SoloMode = 1
	}

	for i, v := range g.Variations {
		joinCmd.Variations[i] = commands.JoinGameVariations{
			Layout:   uint32(v.Layout),
			Entities: uint32(v.Entities),
		}
	}

	g.Lock()
	joinCmd.LeaderID = g.leaderID
	if g.inQuest {
		joinCmd.InQuest = 1
	}

	// Entries works differently than it does for lobbies in that the player data is
	// filled in according to their slot positions.
	for i, oc := range g.clients {
		if oc == nil {
			continue
		}
		joinCmd.Players[i] = buildPlayerLobbyEntry(oc).PlayerLobbyData
	}
	joinCmd.Header.Flags = uint32(g.currentClients)
	g.Unlock()

	return c.Send(ctx, joinCmd)
}

// RemoveClient removes a client from a lobby, resetting the Client's LobbySlotID. If the player
// being removed was the current leader, a new leader is selected from the remaining set of players.
func (g *Game) RemoveClient(ctx context.Context, c *Client) {
	currentLobbySlotID := c.UpdateRoom(nil, 0)

	g.Lock()
	g.clients[currentLobbySlotID] = nil
	g.currentClients--

	if g.currentClients == 0 {
		// All players have left the game; prevent any new players from joining and notify the
		// ship server that it can be cleaned up.
		g.abandoned = true
		g.Unlock()
		return
	}

	// Select a new leader starting from the lowest index
	if g.leaderID == currentLobbySlotID {
		g.leaderID = 0
		for i := range g.clients {
			if g.clients[i] != nil {
				g.leaderID = uint8(i)

				g.clients[i].State.Lock()
				g.sectionID = g.clients[i].State.Character.DisplayData.Visual.SectionID
				g.clients[i].State.Unlock()

				break
			}
		}
	}

	// TODO: This is where we'll need to trigger updating the drop tables to match the new leader.
	// Newserv supports disabling this behavior and only ever using the drop tables (and thus
	// section ID) of the leader that created the game, but for now we just do it.

	g.Unlock()

	// Notify the other players that a player has left the lobby.
	SendLeaveRoomNotifications(ctx, g, c, currentLobbySlotID, commands.RemovePlayerFromGame)
}

// PlayerFinishedBursting relays the notification from a client that they have finished
// loading the game, thus allowing other players to join.
//
// TODO: There is a nasty edge case here (in part stemming from the design of this protocol)
// where a client disconnecting mid-join could leave the lobby in an unjoinable state. I'm
// not certain how to handle that situation wrt the join/notification commands, so punting on
// wrangling that for now as it's going to involve some sort of timed unlock.
func (g *Game) PlayerFinishedBursting() {
	g.Lock()
	g.playerBursting = false
	// Unblock one of the other clients waiting to join, if any.
	g.burstingCond.Signal()
	g.Unlock()
}

// LeaderID returns the slot ID of the current leader.
func (g *Game) LeaderID() uint8 {
	g.Lock()
	defer g.Unlock()
	return g.leaderID
}

// Clients returns the set of clients currently in the game.
func (g *Game) Clients() []*Client {
	g.Lock()
	defer g.Unlock()

	clients := make([]*Client, len(g.clients))
	copy(clients, g.clients[:])
	return clients
}
