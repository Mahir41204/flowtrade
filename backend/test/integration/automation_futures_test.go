package integration

import (
	"net/http"
	"testing"

	"flowtrade/internal/featureflags"
	"flowtrade/internal/models"
	"flowtrade/test/testutil"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// seedFuturesStrategy creates a deployable strategy with a SymbolScoped engine
// key and the given SupportsFutures flag -- the two conditions
// resolveInstrumentType requires for a "futures" deploy.
func seedFuturesStrategy(t *testing.T, db *gorm.DB, supportsFutures bool) uuid.UUID {
	t.Helper()
	s := models.Strategy{
		ID: uuid.New(), Name: "Fut Test " + uuid.NewString()[:8],
		// SymbolScoped but NOT in database.futuresCapableEngineKeys, so the
		// boot backfill never flips SupportsFutures on this fixture -- the
		// test controls it explicitly.
		EngineKey: "rsi2_mean_reversion",
		Category:  "test", Description: "futures gate fixture",
		MinCapital: 1000, IsPublic: true, SupportsFutures: supportsFutures,
	}
	if err := db.Create(&s).Error; err != nil {
		t.Fatalf("seed strategy: %v", err)
	}
	return s.ID
}

func enableFuturesFlag(t *testing.T, r *gin.Engine) {
	t.Helper()
	if err := featureflags.EnsureDefined(featureflags.FlagSingleStockFutures, "futures test"); err != nil {
		t.Fatalf("EnsureDefined: %v", err)
	}
	admin, _ := adminTokenForScope(t, r, "fut-flag-"+uuid.NewString()[:8]+"@example.com", "platform_admin")
	testutil.DoJSON(t, r, http.MethodPatch, "/api/admin/feature-flags/"+featureflags.FlagSingleStockFutures,
		map[string]bool{"enabled": true}, admin, nil)
	t.Cleanup(func() {
		a, _ := adminTokenForScope(t, r, "fut-flag-off-"+uuid.NewString()[:8]+"@example.com", "platform_admin")
		testutil.DoJSON(t, r, http.MethodPatch, "/api/admin/feature-flags/"+featureflags.FlagSingleStockFutures,
			map[string]bool{"enabled": false}, a, nil)
	})
}

// A customer can't deploy a futures automation until the flag is on; once it
// is, the same customer + strategy succeeds.
func TestFuturesDeployGatedByFlag(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "fut-gate-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	testutil.DepositPaper(t, r, token, 2_000_000)
	strategyID := seedFuturesStrategy(t, db, true)

	body := map[string]any{
		"strategy_id": strategyID.String(), "mode": "paper", "capital": 1_000_000,
		"instrument_type": "futures",
	}
	wBlocked := testutil.DoJSON(t, r, http.MethodPost, "/api/automations", body, token, nil)
	if wBlocked.Code != http.StatusForbidden {
		t.Fatalf("futures deploy before flag: status = %d, want 403, body: %s", wBlocked.Code, wBlocked.Body.String())
	}

	enableFuturesFlag(t, r)

	var out struct {
		InstrumentType string `json:"instrument_type"`
	}
	wAllowed := testutil.DoJSON(t, r, http.MethodPost, "/api/automations", body, token, &out)
	if wAllowed.Code != http.StatusCreated {
		t.Fatalf("futures deploy after flag: status = %d, want 201, body: %s", wAllowed.Code, wAllowed.Body.String())
	}
	if out.InstrumentType != "futures" {
		t.Errorf("created automation instrument_type = %q, want futures", out.InstrumentType)
	}
}

func TestFuturesDeployRejectsLiveMode(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	enableFuturesFlag(t, r)
	token, _ := testutil.RegisterAndLogin(t, r, "fut-live-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	testutil.DepositPaper(t, r, token, 2_000_000)
	strategyID := seedFuturesStrategy(t, db, true)

	w := testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
		"strategy_id": strategyID.String(), "mode": "live", "capital": 1_000_000,
		"instrument_type": "futures",
	}, token, nil)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("futures + live: status = %d, want 422, body: %s", w.Code, w.Body.String())
	}
}

func TestFuturesDeployRejectsNonFuturesCapableStrategy(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	enableFuturesFlag(t, r)
	token, _ := testutil.RegisterAndLogin(t, r, "fut-notcap-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	testutil.DepositPaper(t, r, token, 2_000_000)
	strategyID := seedFuturesStrategy(t, db, false) // SupportsFutures = false

	w := testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
		"strategy_id": strategyID.String(), "mode": "paper", "capital": 1_000_000,
		"instrument_type": "futures",
	}, token, nil)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("futures on a non-capable strategy: status = %d, want 422, body: %s", w.Code, w.Body.String())
	}
}

func TestFuturesDeployRejectsEquityCustomPool(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	enableFuturesFlag(t, r)
	token, _ := testutil.RegisterAndLogin(t, r, "fut-pool-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	testutil.DepositPaper(t, r, token, 2_000_000)
	strategyID := seedFuturesStrategy(t, db, true)

	// "RELIANCE" is a cash ticker; a futures deploy's custom pool takes
	// "RELIANCE-FUT" (or the bare underlying, which is normalised) -- a
	// genuinely unknown symbol is rejected.
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
		"strategy_id": strategyID.String(), "mode": "paper", "capital": 1_000_000,
		"instrument_type": "futures", "universe_mode": "custom", "symbols": []string{"NOTAREALTICKER"},
	}, token, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("futures custom pool with a bad symbol: status = %d, want 400, body: %s", w.Code, w.Body.String())
	}
}

func TestFuturesDeployBelowFuturesCapitalFloor(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	enableFuturesFlag(t, r)
	token, _ := testutil.RegisterAndLogin(t, r, "fut-floor-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	testutil.DepositPaper(t, r, token, 2_000_000)
	strategyID := seedFuturesStrategy(t, db, true)

	// Strategy MinCapital is 1000, but the futures floor (config default
	// 300000) applies.
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
		"strategy_id": strategyID.String(), "mode": "paper", "capital": 50_000,
		"instrument_type": "futures",
	}, token, nil)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("futures deploy below the capital floor: status = %d, want 422, body: %s", w.Code, w.Body.String())
	}
}
