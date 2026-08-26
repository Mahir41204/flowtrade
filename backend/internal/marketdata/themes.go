package marketdata

// ThematicBaskets are curated, hand-picked stock rosters for narrow
// investment themes that don't cleanly map to any single Symbol.Sector value
// -- e.g. Defense and Railway names both sit under the broad "Industrials"
// tag here alongside unrelated cement, capital-goods, and engineering
// stocks. engine.ThematicMomentum ranks and trades directly against these
// rosters instead of Sector, so a catalyst-driven rally in one narrow theme
// isn't diluted against unrelated names competing for the same sector slot.
//
// Only add a theme here once its roster is a deliberate, real basket someone
// can name a reason for -- this is not meant to grow into a full taxonomy.
var ThematicBaskets = map[string][]string{
	"Defense": {"HAL", "BEL", "BDL", "COCHINSHIP", "GRSE", "MAZDOCK"},
	"Railway": {"IRCTC", "IRFC", "IRCON", "RVNL", "RAILTEL", "TITAGARH", "RITES", "CONCOR", "BEML"},
}
