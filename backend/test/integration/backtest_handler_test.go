package integration

import (
	"net/http"
	"testing"

	"flowtrade/internal/models"
	"flowtrade/test/testutil"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// seedBacktestableStrategy creates a strategy with a real (non-simulated)
// engine key the daily-bar harness can price -- the shared fixture every
// success-path test in this file builds on.
func seedBacktestableStrategy(t *testing.T, db *gorm.DB, isPublic bool, authorID *uuid.UUID) models.Strategy {
	t.Helper()
	s := models.Strategy{
		ID: uuid.New(), Name: "Handler Test Strategy " + uuid.NewString()[:8], EngineKey: "rsi2_mean_reversion",
		Category: "test", Description: "test fixture", MinCapital: 10000,
		IsPublic: isPublic, AuthorID: authorID,
	}
	if err := db.Create(&s).Error; err != nil {
		t.Fatalf("failed to seed strategy: %v", err)
	}
	// Strategy.IsPublic has gorm:"default:true" -- GORM's Create() omits an
	// explicit false (bool's zero value) from the INSERT, so the column's
	// own default silently wins and the row comes back public regardless of
	// what was asked for. Same gotcha CreateBlend/CreateCustomStrategy work
	// around with an identical follow-up UPDATE (see strategy.go).
	if !isPublic {
		db.Model(&s).Update("is_public", false)
	}
	return s
}

// TestBacktestRunRequiresAuth confirms POST/GET on the backtest routes are
// behind the same JWTAuth every other protected route uses -- a quick sanity
// check, not the focus of this file (the IDOR/gating tests below are).
func TestBacktestRunRequiresAuth(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()

	w := testutil.DoJSON(t, r, http.MethodPost, "/api/strategies/"+uuid.NewString()+"/backtest", nil, "", nil)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("unauthenticated backtest run: status = %d, want 401", w.Code)
	}
}

// TestBacktestRunRefusesAnotherUsersPrivateStrategy is the IDOR check:
// handlers.BacktestHandler.Run and .History both gate on strategyVisibleTo
// (the same private-strategy-ownership check GetById uses), returning 404
// -- not 403 -- so a private strategy's very existence isn't leaked to a
// user who isn't its owner.
func TestBacktestRunRefusesAnotherUsersPrivateStrategy(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()

	ownerToken, ownerIDStr := testutil.RegisterAndLogin(t, r, "bt-owner-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	ownerID := uuid.MustParse(ownerIDStr)
	_ = ownerToken
	strategy := seedBacktestableStrategy(t, db, false, &ownerID)

	intruderToken, _ := testutil.RegisterAndLogin(t, r, "bt-intruder-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")

	wRun := testutil.DoJSON(t, r, http.MethodPost, "/api/strategies/"+strategy.ID.String()+"/backtest", nil, intruderToken, nil)
	if wRun.Code != http.StatusNotFound {
		t.Errorf("backtest run on another user's private strategy: status = %d, want 404, body: %s", wRun.Code, wRun.Body.String())
	}

	wHistory := testutil.DoJSON(t, r, http.MethodGet, "/api/strategies/"+strategy.ID.String()+"/backtests", nil, intruderToken, nil)
	if wHistory.Code != http.StatusNotFound {
		t.Errorf("backtest history on another user's private strategy: status = %d, want 404, body: %s", wHistory.Code, wHistory.Body.String())
	}
}

// TestBacktestRunOwnerCanSeeTheirOwnPrivateStrategy is
// TestBacktestRunRefusesAnotherUsersPrivateStrategy's positive mirror: the
// owner of a private strategy must still be able to run/see its backtests.
func TestBacktestRunOwnerCanSeeTheirOwnPrivateStrategy(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	testutil.SeedMarketBar(t, db, "RELIANCE", 2500)

	ownerToken, ownerIDStr := testutil.RegisterAndLogin(t, r, "bt-owner2-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	ownerID := uuid.MustParse(ownerIDStr)
	strategy := seedBacktestableStrategy(t, db, false, &ownerID)

	w := testutil.DoJSON(t, r, http.MethodPost, "/api/strategies/"+strategy.ID.String()+"/backtest", nil, ownerToken, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("owner's own backtest run: status = %d, want 201, body: %s", w.Code, w.Body.String())
	}
}

// TestBacktestRunUpdatesMarketplaceOnlyForDefaultUniverse is the HTTP-layer
// version of backtest_persist_test.go's TestRunAndPersistUpdatesMarketplaceOnlyWhenTold
// -- that test calls backtest.RunAndPersist directly with an explicit
// updateMarketplace bool; this one confirms the HANDLER actually derives
// that bool correctly from the calling user's OWN resolved universe
// (engine.ResolveUniverse via UniverseModeWatchlist), which is real
// unexercised logic in handlers.BacktestHandler.Run itself (see its own doc
// comment on why a narrowed watchlist run must never update the shared
// marketplace card).
func TestBacktestRunUpdatesMarketplaceOnlyForDefaultUniverse(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	testutil.SeedMarketBar(t, db, "RELIANCE", 2500)
	testutil.SeedMarketBar(t, db, "TCS", 3800)

	strategy := seedBacktestableStrategy(t, db, true, nil)

	// User with an empty watchlist -- ResolveUniverse falls back to the full
	// default index (engine.UniverseDefault), so this run must be canonical.
	defaultUserToken, _ := testutil.RegisterAndLogin(t, r, "bt-default-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")

	var defaultResp struct {
		UpdatedMarketplace bool   `json:"updated_marketplace"`
		UniverseSource     string `json:"universe_source"`
	}
	wDefault := testutil.DoJSON(t, r, http.MethodPost, "/api/strategies/"+strategy.ID.String()+"/backtest", nil, defaultUserToken, &defaultResp)
	if wDefault.Code != http.StatusCreated {
		t.Fatalf("default-universe backtest run: status = %d, want 201, body: %s", wDefault.Code, wDefault.Body.String())
	}
	if !defaultResp.UpdatedMarketplace {
		t.Errorf("updated_marketplace = false for an empty-watchlist (default-universe) run, want true (source: %q)", defaultResp.UniverseSource)
	}

	// User with a real, narrow watchlist -- ResolveUniverse returns
	// UniverseWatchlist, a narrowed pool, so this run must NOT speak for
	// the shared marketplace card.
	narrowUserToken, _ := testutil.RegisterAndLogin(t, r, "bt-narrow-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	wAdd := testutil.DoJSON(t, r, http.MethodPost, "/api/watchlist", map[string]string{"symbol": "RELIANCE"}, narrowUserToken, nil)
	if wAdd.Code != http.StatusCreated && wAdd.Code != http.StatusOK {
		t.Fatalf("add to watchlist: status = %d, want 200/201, body: %s", wAdd.Code, wAdd.Body.String())
	}

	var narrowResp struct {
		UpdatedMarketplace bool   `json:"updated_marketplace"`
		UniverseSource     string `json:"universe_source"`
	}
	wNarrow := testutil.DoJSON(t, r, http.MethodPost, "/api/strategies/"+strategy.ID.String()+"/backtest", nil, narrowUserToken, &narrowResp)
	if wNarrow.Code != http.StatusCreated {
		t.Fatalf("narrow-universe backtest run: status = %d, want 201, body: %s", wNarrow.Code, wNarrow.Body.String())
	}
	if narrowResp.UpdatedMarketplace {
		t.Errorf("updated_marketplace = true for a narrowed-watchlist run, want false (source: %q) -- this would let any user redefine the shared marketplace stats", narrowResp.UniverseSource)
	}
}

// TestBacktestRunReturns422ForNoUsableHistory confirms
// backtest.ErrNoUsableHistory surfaces as 422 (an answerable "not enough
// data yet", meant to be read by the user) rather than 500 (handlers.
// BacktestHandler.Run's own doc comment on this distinction). Scoped to a
// symbol (COLPAL) no other test in this package ever seeds bars for, and
// narrowed to just that symbol via the caller's own watchlist -- the
// default (no-watchlist) universe would include RELIANCE/TCS/etc, which
// OTHER tests in this shared, never-truncated market_bars fixture (see
// testutil.SeedMarketBar's own doc comment) may already have seeded by the
// time this test runs.
func TestBacktestRunReturns422ForNoUsableHistory(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	strategy := seedBacktestableStrategy(t, db, true, nil)

	token, _ := testutil.RegisterAndLogin(t, r, "bt-nohist-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	wAdd := testutil.DoJSON(t, r, http.MethodPost, "/api/watchlist", map[string]string{"symbol": "COLPAL"}, token, nil)
	if wAdd.Code != http.StatusCreated {
		t.Fatalf("add to watchlist: status = %d, want 201, body: %s", wAdd.Code, wAdd.Body.String())
	}

	w := testutil.DoJSON(t, r, http.MethodPost, "/api/strategies/"+strategy.ID.String()+"/backtest", nil, token, nil)
	if w.Code != http.StatusUnprocessableEntity {
		t.Errorf("backtest with no market history: status = %d, want 422, body: %s", w.Code, w.Body.String())
	}
}

// TestBacktestRunReturns422ForUnsupportedStrategy confirms
// backtest.ErrNotBacktestable (a session-timed strategy the daily-bar
// harness structurally can't price, see models.BacktestUnsupported) also
// surfaces as 422, not 500 -- this is a "can't answer that", not a server
// fault.
func TestBacktestRunReturns422ForUnsupportedStrategy(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	testutil.SeedMarketBar(t, db, "RELIANCE", 2500)

	strategy := models.Strategy{
		ID: uuid.New(), Name: "Unsupported Session Strategy", EngineKey: "overnight_drift",
		Category: "test", Description: "test fixture", MinCapital: 10000, IsPublic: true,
	}
	if err := db.Create(&strategy).Error; err != nil {
		t.Fatalf("failed to seed strategy: %v", err)
	}

	token, _ := testutil.RegisterAndLogin(t, r, "bt-unsupported-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/strategies/"+strategy.ID.String()+"/backtest", nil, token, nil)
	if w.Code != http.StatusUnprocessableEntity {
		t.Errorf("backtest of an unsupported strategy: status = %d, want 422, body: %s", w.Code, w.Body.String())
	}
}
