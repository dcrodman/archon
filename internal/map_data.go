package internal

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
)

// Directory name (relative to the base server directory) containing the
// various map data files required by the server.
const mapsDirName = "maps"

// Area identifies a game area across all episodes. Unlike floor numbers,  which
// start a 0 for each episode, areas are unique and are used to index the
// SetDataTable, drop tables, etc
type Area uint8

const (
	// Episode 1
	AreaPioneer2Ep1 Area = 0x00
	AreaForest1     Area = 0x01
	AreaForest2     Area = 0x02
	AreaCaves1      Area = 0x03
	AreaCaves2      Area = 0x04
	AreaCaves3      Area = 0x05
	AreaMines1      Area = 0x06
	AreaMines2      Area = 0x07
	AreaRuins1      Area = 0x08
	AreaRuins2      Area = 0x09
	AreaRuins3      Area = 0x0A
	AreaDragon      Area = 0x0B
	AreaDeRolLe     Area = 0x0C
	AreaVolOpt      Area = 0x0D
	AreaDarkFalz    Area = 0x0E
	AreaLobby       Area = 0x0F
	AreaSpaceship   Area = 0x10 // VS1 (battle mode)
	AreaPalace      Area = 0x11 // VS2 (battle mode)

	// Episode 2
	AreaPioneer2Ep2        Area = 0x12 // Lab
	AreaVRTempleAlpha      Area = 0x13
	AreaVRTempleBeta       Area = 0x14
	AreaVRSpaceshipAlpha   Area = 0x15
	AreaVRSpaceshipBeta    Area = 0x16
	AreaCentralControlArea Area = 0x17
	AreaJungleNorth        Area = 0x18
	AreaJungleEast         Area = 0x19
	AreaMountain           Area = 0x1A
	AreaSeaside            Area = 0x1B
	AreaSeabedUpper        Area = 0x1C
	AreaSeabedLower        Area = 0x1D
	AreaGalGryphon         Area = 0x1E
	AreaOlgaFlow           Area = 0x1F
	AreaBarbaRay           Area = 0x20
	AreaGolDragon          Area = 0x21
	AreaSeasideNight       Area = 0x22
	AreaControlTower       Area = 0x23

	// Episode 4
	AreaCraterEast     Area = 0x24
	AreaCraterWest     Area = 0x25
	AreaCraterSouth    Area = 0x26
	AreaCraterNorth    Area = 0x27
	AreaCraterInterior Area = 0x28
	AreaDesert1        Area = 0x29
	AreaDesert2        Area = 0x2A
	AreaDesert3        Area = 0x2B
	AreaSaintMilion    Area = 0x2C // Boss arena
	AreaPioneer2Ep4    Area = 0x2D
	AreaTest           Area = 0x2E

	// AreaNone indicates floor that doesn't exist in an episode.
	AreaNone Area = 0xFF
)

type SetEntry struct {
	ObjectBasename string // + "o.dat"
	EnemyBasename  string // + "e.dat" / ".evt"
	AreaSetup      string // client geometry; unused by server
}

// SetDataTable is one parsed SetDataTable*.rel, which maps each area's layout and entity
// (enemy, object, and event) variations to the basenames of the map files containing each
// the data for those variations.
//
// Indexed by [area][layout][entity].
type SetDataTable [][][]SetEntry

// SetDataTables contains the SetDataTable for free play maps across various modes.
var SetDataTables = struct {
	Online         SetDataTable
	OnlineUltimate SetDataTable
	Solo           SetDataTable
	SoloUltimate   SetDataTable
}{}

// Entry returns the map filenames for the given area and variation, or false if the
// table doesn't contain that combination.
func (t SetDataTable) Entry(area uint8, layout, entities uint32) (SetEntry, bool) {
	if int(area) >= len(t) || uint64(layout) >= uint64(len(t[area])) ||
		uint64(entities) >= uint64(len(t[area][layout])) {
		return SetEntry{}, false
	}
	return t[area][layout][entities], true
}

// SetDataTableFor returns the appropriate SetDataTable for a game.
func SetDataTableFor(mode GameMode, difficulty GameDifficulty, episode GameEpisode) SetDataTable {
	if mode == SoloMode {
		if difficulty == Ultimate && episode == Episode1 {
			return SetDataTables.SoloUltimate
		}
		return SetDataTables.Solo
	}
	if difficulty == Ultimate && episode == Episode1 {
		return SetDataTables.OnlineUltimate
	}
	return SetDataTables.Online
}

// FloorIndexToArea maps a floor (zero-indexed per episode; 0-17) to an Area identifier.
func FloorIndexToArea(episode GameEpisode, floor uint8) Area {
	switch episode {
	case Episode1:
		if floor <= 17 {
			return Area(floor)
		}
	case Episode2:
		if floor <= 17 {
			return Area(floor + 18)
		}
	case Episode4:
		if floor == 0 {
			return AreaPioneer2Ep4
		} else if floor == 10 {
			return AreaTest
		} else if floor <= 10 {
			return Area(floor + 36 - 1)
		}
	}
	return AreaNone
}

// GameVariations stores a single area's possible map layouts and the number of entity
// layouts within those layouts.
type GameVariations struct {
	Layout   int
	Entities int
}

// These are the maximum values of each variation (layout and entity) supported by
// each area, used to to generate different variations per game. Areas not present
// in this map should be treated as having a single variation.
//
// Perhaps confusingly, this information also exists in the SetDataTable entries in
// the form of len({SetDataTable}[area]) (for layouts) and len({SetDataTable}[area][layout])
// (for entities). However for some unknowable reason, the SetDataTable*.rel files contain
// entries for maps that do not exist (cave 1 for instance has 6 layouts). This table acts as
// a cap to prevent those layouts from being selected and since we know the contents of the
// SetDataTable*.rel are all >= these values (meaning we aren't missing any maps), we can
// treat this table as authoritative.
var MaxVariations = map[Area]struct {
	Multiplayer GameVariations
	Solo        GameVariations
}{
	// Episode 1.
	AreaPioneer2Ep1: {GameVariations{Layout: 1, Entities: 1}, GameVariations{Layout: 1, Entities: 1}},
	AreaForest1:     {GameVariations{Layout: 1, Entities: 5}, GameVariations{Layout: 1, Entities: 3}},
	AreaForest2:     {GameVariations{Layout: 1, Entities: 5}, GameVariations{Layout: 1, Entities: 3}},
	AreaCaves1:      {GameVariations{Layout: 3, Entities: 2}, GameVariations{Layout: 3, Entities: 1}},
	AreaCaves2:      {GameVariations{Layout: 3, Entities: 2}, GameVariations{Layout: 3, Entities: 1}},
	AreaCaves3:      {GameVariations{Layout: 3, Entities: 2}, GameVariations{Layout: 3, Entities: 1}},
	AreaMines1:      {GameVariations{Layout: 3, Entities: 2}, GameVariations{Layout: 3, Entities: 2}},
	AreaMines2:      {GameVariations{Layout: 3, Entities: 2}, GameVariations{Layout: 3, Entities: 2}},
	AreaRuins1:      {GameVariations{Layout: 3, Entities: 2}, GameVariations{Layout: 3, Entities: 2}},
	AreaRuins2:      {GameVariations{Layout: 3, Entities: 2}, GameVariations{Layout: 3, Entities: 2}},
	AreaRuins3:      {GameVariations{Layout: 3, Entities: 2}, GameVariations{Layout: 3, Entities: 2}},
	AreaDragon:      {GameVariations{Layout: 1, Entities: 1}, GameVariations{Layout: 1, Entities: 1}},
	AreaDeRolLe:     {GameVariations{Layout: 1, Entities: 1}, GameVariations{Layout: 1, Entities: 1}},
	AreaVolOpt:      {GameVariations{Layout: 1, Entities: 1}, GameVariations{Layout: 1, Entities: 1}},
	AreaDarkFalz:    {GameVariations{Layout: 1, Entities: 1}, GameVariations{Layout: 1, Entities: 1}},
	AreaLobby:       {GameVariations{Layout: 10, Entities: 1}, GameVariations{Layout: 10, Entities: 1}},
	// Episode 2.
	AreaPioneer2Ep2:        {GameVariations{Layout: 1, Entities: 1}, GameVariations{Layout: 1, Entities: 1}},
	AreaVRTempleAlpha:      {GameVariations{Layout: 2, Entities: 1}, GameVariations{Layout: 2, Entities: 1}},
	AreaVRTempleBeta:       {GameVariations{Layout: 2, Entities: 1}, GameVariations{Layout: 2, Entities: 1}},
	AreaVRSpaceshipAlpha:   {GameVariations{Layout: 2, Entities: 1}, GameVariations{Layout: 2, Entities: 1}},
	AreaVRSpaceshipBeta:    {GameVariations{Layout: 2, Entities: 1}, GameVariations{Layout: 2, Entities: 1}},
	AreaCentralControlArea: {GameVariations{Layout: 1, Entities: 3}, GameVariations{Layout: 1, Entities: 3}},
	AreaJungleNorth:        {GameVariations{Layout: 1, Entities: 3}, GameVariations{Layout: 1, Entities: 3}},
	AreaJungleEast:         {GameVariations{Layout: 1, Entities: 3}, GameVariations{Layout: 1, Entities: 3}},
	AreaMountain:           {GameVariations{Layout: 2, Entities: 2}, GameVariations{Layout: 2, Entities: 2}},
	AreaSeaside:            {GameVariations{Layout: 1, Entities: 3}, GameVariations{Layout: 1, Entities: 3}},
	AreaSeabedUpper:        {GameVariations{Layout: 2, Entities: 2}, GameVariations{Layout: 2, Entities: 1}},
	AreaSeabedLower:        {GameVariations{Layout: 2, Entities: 2}, GameVariations{Layout: 2, Entities: 1}},
	AreaGalGryphon:         {GameVariations{Layout: 1, Entities: 1}, GameVariations{Layout: 1, Entities: 1}},
	AreaOlgaFlow:           {GameVariations{Layout: 1, Entities: 1}, GameVariations{Layout: 1, Entities: 1}},
	AreaBarbaRay:           {GameVariations{Layout: 1, Entities: 1}, GameVariations{Layout: 1, Entities: 1}},
	AreaGolDragon:          {GameVariations{Layout: 1, Entities: 1}, GameVariations{Layout: 1, Entities: 1}},
	// Episode 4.
	AreaPioneer2Ep4:    {GameVariations{Layout: 1, Entities: 1}, GameVariations{Layout: 1, Entities: 1}},
	AreaCraterEast:     {GameVariations{Layout: 1, Entities: 3}, GameVariations{Layout: 1, Entities: 3}},
	AreaCraterWest:     {GameVariations{Layout: 1, Entities: 3}, GameVariations{Layout: 1, Entities: 3}},
	AreaCraterSouth:    {GameVariations{Layout: 1, Entities: 3}, GameVariations{Layout: 1, Entities: 3}},
	AreaCraterNorth:    {GameVariations{Layout: 1, Entities: 3}, GameVariations{Layout: 1, Entities: 3}},
	AreaCraterInterior: {GameVariations{Layout: 1, Entities: 3}, GameVariations{Layout: 1, Entities: 3}},
	AreaDesert1:        {GameVariations{Layout: 3, Entities: 1}, GameVariations{Layout: 3, Entities: 1}},
	AreaDesert2:        {GameVariations{Layout: 1, Entities: 3}, GameVariations{Layout: 1, Entities: 3}},
	AreaDesert3:        {GameVariations{Layout: 3, Entities: 1}, GameVariations{Layout: 3, Entities: 1}},
	AreaSaintMilion:    {GameVariations{Layout: 1, Entities: 1}, GameVariations{Layout: 1, Entities: 1}},
	AreaTest:           {GameVariations{Layout: 1, Entities: 1}, GameVariations{Layout: 1, Entities: 1}},
}

// LoadMapData ingests the contents of server/maps.
func LoadMapData() error {
	var errs [4]error
	SetDataTables.Online, errs[0] = parseSetDataTable("SetDataTableOn.rel")
	SetDataTables.Solo, errs[1] = parseSetDataTable("SetDataTableOff.rel")
	SetDataTables.OnlineUltimate, errs[2] = parseSetDataTable("SetDataTableOnUlti.rel")
	SetDataTables.SoloUltimate, errs[3] = parseSetDataTable("SetDataTableOffUlti.rel")
	return errors.Join(errs[:]...)
}

// parseSetDataTable populates the setEntries slice with the parsed contents of filename, which
// is epxected to be a SetDataTable*.rel. The layout of this file is confusing and consists of
// several layers of tables all in service of mapping different level layouts to their associated
// .dat and .evt filenames. The files are of the format:
//
// [filename pool]               NUL-terminated strings, shared between entries
// [per area, repeated]
//
//	[entity variation tables] 3 x u32 string offsets each
//	[layout table]            {u32 offset, u32 count} per layout
//
// [areas table]                 {u32 offset, u32 count} per area
// [root pointer]                u32 offset of the areas table
// [relocation table]            ignored by the server
// [footer]                      0x20 bytes; root_offset at +0x10
//
// As an example, here is the process for initializing the first entry from SetDataTableOn.rel:
//
// root pointer @ 0x2A30 = 0x23fc (9212) (root offset)
// root offset @ 0x23fc = 0x2284 (8836) (layout table offset)
//
// layout table offset @ 0x2284 = 0x1528 (5416)
// layout table count @ (layout table offset + 4) = 0x01
// entities table offset @ 0x1528 = 0x151C (5404)
// entities table count @ (entities table offset + 4) = 0x01
//
// entry offset @ 0x151C = 0x0 = map_city00_00 (object)
// entry offset @ 0x151C + 4 = 0x0 = map_city00_00 (entity)
// entry offset @ 0x151C + 8 = 0x10 = map_city00 (area)
func parseSetDataTable(filename string) (SetDataTable, error) {
	data, err := readMapFile(filename)
	if err != nil {
		return nil, err
	}
	if len(data) < 0x20 {
		return nil, fmt.Errorf("set data table too small")
	}

	var (
		readUint32 = func(data []byte) uint32 {
			return binary.LittleEndian.Uint32(data)
		}
		readCStr = func(data []byte) string {
			end := bytes.IndexByte(data, 0)
			return string(data[:end])
		}

		// Figure out where the areas table starts. We do this by taking the uint32 pointer (i.e. offset)
		// from the footer (starting at byte 16) and using that to offset into the file.
		rootPointer = readUint32(data[(len(data) - 0x10):])

		areasTableOffset = readUint32(data[rootPointer:])
		// The file doesn't store the number of areas, however the areas table sits immediately
		// before the root pointer so its length is the distance between the two.
		numAreas = (rootPointer - areasTableOffset) / 8
	)

	SetEntries := make(SetDataTable, numAreas)

	for area := range numAreas {
		// Each area entry consists of a 4-byte offset to its layout table, followed by a 4-byte
		// count of the number of those layouts.
		layoutsOffset := readUint32(data[areasTableOffset+(area*8):])
		numLayouts := readUint32(data[areasTableOffset+(area*8)+4:])

		for layout := range numLayouts {
			// Each layout entry consists of a 4-byte offset to its entity variation table, followed
			// by a 4-byte count of the number of those layouts.
			entitiesOffset := readUint32(data[layoutsOffset+(layout*8):])
			numEntities := readUint32(data[layoutsOffset+(layout*8)+4:])

			var entries []SetEntry
			for entity := range numEntities {
				// Each entity variation consists of three 4-byte offsets (pointing to the filenames).
				var (
					off       = entitiesOffset + (entity * 12)
					objectOff = readUint32(data[off:])
					enemyOff  = readUint32(data[off+4:])
					areaOff   = readUint32(data[off+8:])
				)
				entries = append(entries, SetEntry{
					ObjectBasename: readCStr(data[objectOff:]),
					EnemyBasename:  readCStr(data[enemyOff:]),
					AreaSetup:      readCStr(data[areaOff:]),
				})
			}
			SetEntries[area] = append(SetEntries[area], entries)
		}
	}
	return SetEntries, nil
}

func readMapFile(filename string) ([]byte, error) {
	data, err := os.ReadFile(fmt.Sprintf("%s/%s", mapsDirName, filename))
	if err != nil {
		return nil, fmt.Errorf("reading map file: %w", err)
	}
	return data, nil
}
