package integration

import (
	"net/http"
	"testing"

	"flowtrade/test/testutil"

	"github.com/google/uuid"
)

// TestAdminStrategyViewsMaskPrivateBlendNames is a regression test for a real
// privacy leak: GetStrategyPnL and the unscoped GetAutomations both used to
// return a private blend's real, owner-chosen name to every admin, since
// neither filtered on Strategy.IsPublic the way the regular marketplace
// (strategyVisibleTo, GetPublic) already did. A blend explicitly created
// private showed up by name in a platform-wide admin table before its owner
// ever chose to share it -- exactly what an admin noticed happening with
// another account's blend. The fix masks the name (not the numbers) on
// platform-wide/browse-all views, and leaves it real when an admin has
// drilled into one already-identified user via ?user_id= (see
// GetAutomations' own doc comment for why that split exists).
func TestAdminStrategyViewsMaskPrivateBlendNames(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()

	ownerToken, ownerID := testutil.RegisterAndLogin(t, r, "blend-owner-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	testutil.DepositPaper(t, r, ownerToken, 50000)
	strategyA := seedRegisteredStrategy(t, db, "registered")
	strategyB := seedRegisteredStrategy(t, db, "registered")

	const realName = "Owner's Secret Blend"
	var blend struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	wBlend := testutil.DoJSON(t, r, http.MethodPost, "/api/strategies/blend", map[string]any{
		"name":         realName,
		"strategy_ids": []string{strategyA.String(), strategyB.String()},
		"weights":      []float64{50, 50},
		"is_public":    false,
	}, ownerToken, &blend)
	if wBlend.Code != http.StatusCreated {
		t.Fatalf("create blend: status = %d, want 201, body: %s", wBlend.Code, wBlend.Body.String())
	}
	if blend.Name != realName {
		t.Fatalf("blend creation itself should still return the real name to its owner: got %q", blend.Name)
	}

	adminToken, _ := adminTokenFor(t, r, "blend-admin-"+uuid.NewString()[:8]+"@example.com")

	t.Run("strategy P&L leaderboard masks it", func(t *testing.T) {
		var rows []struct {
			StrategyID string `json:"strategy_id"`
			Name       string `json:"name"`
		}
		w := testutil.DoJSON(t, r, http.MethodGet, "/api/admin/strategy-pnl", nil, adminToken, &rows)
		if w.Code != http.StatusOK {
			t.Fatalf("strategy-pnl: status = %d, want 200, body: %s", w.Code, w.Body.String())
		}
		found := false
		for _, row := range rows {
			if row.StrategyID != blend.ID {
				continue
			}
			found = true
			if row.Name != "Private blend" {
				t.Errorf("strategy-pnl leaked the private blend's real name: got %q, want \"Private blend\"", row.Name)
			}
		}
		if !found {
			t.Fatalf("expected the private blend to appear (masked) in strategy-pnl -- it should still be listed, just not by name")
		}
	})

	t.Run("unscoped automations tab masks it, per-user drill-down does not", func(t *testing.T) {
		var auto struct {
			ID string `json:"id"`
		}
		wDeploy := testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
			"strategy_id": blend.ID, "mode": "paper", "capital": 5000,
		}, ownerToken, &auto)
		if wDeploy.Code != http.StatusCreated {
			t.Fatalf("deploy the private blend: status = %d, want 201, body: %s", wDeploy.Code, wDeploy.Body.String())
		}

		type automationRow struct {
			Strategies struct {
				Name string `json:"name"`
			} `json:"strategies"`
		}

		var unscoped []automationRow
		wAll := testutil.DoJSON(t, r, http.MethodGet, "/api/admin/automations", nil, adminToken, &unscoped)
		if wAll.Code != http.StatusOK {
			t.Fatalf("admin automations (unscoped): status = %d, want 200, body: %s", wAll.Code, wAll.Body.String())
		}
		sawMasked := false
		for _, a := range unscoped {
			if a.Strategies.Name == realName {
				t.Fatalf("unscoped admin automations leaked the real private blend name")
			}
			if a.Strategies.Name == "Private blend" {
				sawMasked = true
			}
		}
		if !sawMasked {
			t.Fatalf("expected the deployed private blend to appear masked in the unscoped admin automations list")
		}

		var scoped []automationRow
		wScoped := testutil.DoJSON(t, r, http.MethodGet, "/api/admin/automations?user_id="+ownerID, nil, adminToken, &scoped)
		if wScoped.Code != http.StatusOK {
			t.Fatalf("admin automations (scoped to owner): status = %d, want 200, body: %s", wScoped.Code, wScoped.Body.String())
		}
		sawRealName := false
		for _, a := range scoped {
			if a.Strategies.Name == realName {
				sawRealName = true
			}
		}
		if !sawRealName {
			t.Fatalf("expected the real blend name to be visible when an admin drills into this specific user's automations -- that's a targeted compliance review, not browsing")
		}
	})
}
