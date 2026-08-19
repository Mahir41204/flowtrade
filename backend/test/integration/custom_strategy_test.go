package integration

import (
	"net/http"
	"testing"

	"flowtrade/test/testutil"

	"github.com/google/uuid"
)

// validRuleDefinition returns a minimal, valid custom_rule_v1 rule tree --
// mirrors engine.CustomRuleDefinition's JSON shape exactly as the frontend
// builder (marketplace/build.tsx) sends it.
func validRuleDefinition() map[string]any {
	return map[string]any{
		"entry": map[string]any{
			"operator": "AND",
			"conditions": []map[string]any{
				{
					"left":       map[string]any{"indicator": "RSI", "period": 2},
					"comparator": "<",
					"right":      map[string]any{"indicator": "CONST", "value": 30},
				},
			},
		},
		"exit": map[string]any{
			"operator": "AND",
			"conditions": []map[string]any{
				{
					"left":       map[string]any{"indicator": "RSI", "period": 2},
					"comparator": ">",
					"right":      map[string]any{"indicator": "CONST", "value": 70},
				},
			},
		},
		"maxPositions": 10,
	}
}

// TestCreateCustomStrategyHappyPath exercises the real HTTP path end to end:
// a logged-in user posts a rule tree, and the resulting Strategy row is
// created with the right EngineKey and defaults, private by default.
func TestCreateCustomStrategyHappyPath(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "builder-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")

	var strat struct {
		ID         string  `json:"id"`
		Name       string  `json:"name"`
		EngineKey  string  `json:"engine_key"`
		IsPublic   bool    `json:"is_public"`
		AuthorID   string  `json:"author_id"`
		RiskLevel  string  `json:"risk_level"`
		MinCapital float64 `json:"min_capital"`
	}
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/strategies/custom", map[string]any{
		"name":  "RSI Dip Buyer",
		"rules": validRuleDefinition(),
	}, token, &strat)

	if w.Code != http.StatusCreated {
		t.Fatalf("create custom strategy: status = %d, want 201, body: %s", w.Code, w.Body.String())
	}
	if strat.EngineKey != "custom_rule_v1" {
		t.Errorf("engine_key = %q, want custom_rule_v1", strat.EngineKey)
	}
	if strat.Name != "RSI Dip Buyer" {
		t.Errorf("name = %q, want %q", strat.Name, "RSI Dip Buyer")
	}
	if strat.IsPublic {
		t.Errorf("is_public = true, want false (default)")
	}
	if strat.AuthorID == "" {
		t.Errorf("expected author_id to be set to the creating user")
	}
	if strat.MinCapital <= 0 {
		t.Errorf("min_capital = %v, want the column default (>0)", strat.MinCapital)
	}

	// GetById should report this EngineKey as universe-scoped -- it's in
	// universeScopedEngineKeys (engine/universe.go), so the deploy page's
	// per-automation symbol picker should be offered for it.
	var byId struct {
		SymbolScoped bool `json:"symbol_scoped"`
	}
	wGet := testutil.DoJSON(t, r, http.MethodGet, "/api/strategies/"+strat.ID, nil, token, &byId)
	if wGet.Code != http.StatusOK {
		t.Fatalf("get strategy: status = %d, want 200, body: %s", wGet.Code, wGet.Body.String())
	}
	if !byId.SymbolScoped {
		t.Errorf("expected custom_rule_v1 to be reported symbol_scoped=true")
	}
}

// TestCreateCustomStrategyIsPublicHonored regression-tests the same GORM
// zero-value-omission gotcha CreateBlend already works around (see
// StrategyHandler.CreateCustomStrategy's own comment) -- an explicit
// is_public:false must actually persist as false, not silently become the
// column's true default.
func TestCreateCustomStrategyIsPublicHonored(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "builder-pub-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")

	cases := []struct {
		name     string
		isPublic bool
	}{
		{"explicit private", false},
		{"explicit public", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var strat struct {
				IsPublic bool `json:"is_public"`
			}
			w := testutil.DoJSON(t, r, http.MethodPost, "/api/strategies/custom", map[string]any{
				"name":      "Test " + tc.name,
				"rules":     validRuleDefinition(),
				"is_public": tc.isPublic,
			}, token, &strat)
			if w.Code != http.StatusCreated {
				t.Fatalf("create: status = %d, want 201, body: %s", w.Code, w.Body.String())
			}
			if strat.IsPublic != tc.isPublic {
				t.Errorf("is_public = %v, want %v", strat.IsPublic, tc.isPublic)
			}
		})
	}
}

// TestCreateCustomStrategyValidation exercises the HTTP-level validation
// gate (engine.ValidateCustomRuleDefinition, called before anything is
// persisted).
func TestCreateCustomStrategyValidation(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "builder-val-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")

	t.Run("empty entry conditions", func(t *testing.T) {
		w := testutil.DoJSON(t, r, http.MethodPost, "/api/strategies/custom", map[string]any{
			"name": "No Entry",
			"rules": map[string]any{
				"entry": map[string]any{"conditions": []map[string]any{}},
				"exit":  map[string]any{"conditions": []map[string]any{}},
			},
		}, token, nil)
		if w.Code != http.StatusBadRequest {
			t.Errorf("status = %d, want 400, body: %s", w.Code, w.Body.String())
		}
	})

	t.Run("no exit and no stop-loss", func(t *testing.T) {
		def := validRuleDefinition()
		def["exit"] = map[string]any{"conditions": []map[string]any{}}
		w := testutil.DoJSON(t, r, http.MethodPost, "/api/strategies/custom", map[string]any{
			"name":  "No Exit No Stop",
			"rules": def,
		}, token, nil)
		if w.Code != http.StatusBadRequest {
			t.Errorf("status = %d, want 400, body: %s", w.Code, w.Body.String())
		}
	})

	t.Run("unknown indicator", func(t *testing.T) {
		def := validRuleDefinition()
		def["entry"] = map[string]any{
			"conditions": []map[string]any{
				{
					"left":       map[string]any{"indicator": "MOON_PHASE", "period": 14},
					"comparator": "<",
					"right":      map[string]any{"indicator": "CONST", "value": 30},
				},
			},
		}
		w := testutil.DoJSON(t, r, http.MethodPost, "/api/strategies/custom", map[string]any{
			"name":  "Bad Indicator",
			"rules": def,
		}, token, nil)
		if w.Code != http.StatusBadRequest {
			t.Errorf("status = %d, want 400, body: %s", w.Code, w.Body.String())
		}
	})

	t.Run("missing name", func(t *testing.T) {
		w := testutil.DoJSON(t, r, http.MethodPost, "/api/strategies/custom", map[string]any{
			"rules": validRuleDefinition(),
		}, token, nil)
		if w.Code != http.StatusBadRequest {
			t.Errorf("status = %d, want 400, body: %s", w.Code, w.Body.String())
		}
	})
}

// TestCreateCustomStrategyPerUserCap confirms the anti-abuse ceiling
// (maxCustomStrategiesPerUser) actually engages once one user has authored
// that many.
func TestCreateCustomStrategyPerUserCap(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "builder-cap-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")

	const cap = 20
	for i := 0; i < cap; i++ {
		w := testutil.DoJSON(t, r, http.MethodPost, "/api/strategies/custom", map[string]any{
			"name":  "Strategy",
			"rules": validRuleDefinition(),
		}, token, nil)
		if w.Code != http.StatusCreated {
			t.Fatalf("create #%d: status = %d, want 201, body: %s", i+1, w.Code, w.Body.String())
		}
	}

	w := testutil.DoJSON(t, r, http.MethodPost, "/api/strategies/custom", map[string]any{
		"name":  "One Too Many",
		"rules": validRuleDefinition(),
	}, token, nil)
	if w.Code != http.StatusTooManyRequests {
		t.Errorf("create #%d: status = %d, want 429, body: %s", cap+1, w.Code, w.Body.String())
	}
}
