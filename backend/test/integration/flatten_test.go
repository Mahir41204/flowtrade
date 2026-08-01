package integration

import (
	"net/http"
	"testing"

	"flowtrade/internal/models"
	"flowtrade/test/testutil"

	"github.com/google/uuid"
)

// These tests exist because FlattenAll is the single most consequential
// endpoint in this codebase (see handlers.FlattenHandler.FlattenAll's own
// doc comment) -- its gating needs to be verified, not just reviewed.

func TestFlattenAllRequiresAdminRole(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, userID := testutil.RegisterAndLogin(t, r, "flatten-non-admin@example.com", "correct-horse-battery-staple")

	w := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/users/"+userID+"/flatten",
		map[string]any{"confirm": "FLATTEN ALL POSITIONS"}, token, nil)

	if w.Code != http.StatusForbidden {
		t.Fatalf("flatten-all as a non-admin: status = %d, want 403, body: %s", w.Code, w.Body.String())
	}
}

func TestFlattenAllRequiresExactConfirmationPhrase(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	adminToken, _ := adminTokenFor(t, r, "flatten-confirm-admin@example.com")
	_, targetUserID := testutil.RegisterAndLogin(t, r, "flatten-confirm-target@example.com", "correct-horse-battery-staple")

	cases := []struct {
		name string
		body map[string]any
	}{
		{"missing confirm field", map[string]any{}},
		{"boolean true instead of the phrase", map[string]any{"confirm": true}},
		{"close but wrong phrase", map[string]any{"confirm": "flatten all positions"}},
		{"empty string", map[string]any{"confirm": ""}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/users/"+targetUserID+"/flatten",
				tc.body, adminToken, nil)
			if w.Code != http.StatusBadRequest {
				t.Errorf("flatten-all with %s: status = %d, want 400, body: %s", tc.name, w.Code, w.Body.String())
			}
		})
	}
}

func TestFlattenAllWithCorrectPhraseAndNoConnectionsSucceedsAsNoOp(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	adminToken, _ := adminTokenFor(t, r, "flatten-noop-admin@example.com")
	_, targetUserID := testutil.RegisterAndLogin(t, r, "flatten-noop-target@example.com", "correct-horse-battery-staple")

	var resp struct {
		OrdersCancelled int `json:"orders_cancelled"`
		PositionsClosed int `json:"positions_closed"`
		Errors          int `json:"errors"`
	}
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/users/"+targetUserID+"/flatten",
		map[string]any{"confirm": "FLATTEN ALL POSITIONS"}, adminToken, &resp)

	if w.Code != http.StatusOK {
		t.Fatalf("flatten-all with no broker connections: status = %d, want 200, body: %s", w.Code, w.Body.String())
	}
	if resp.OrdersCancelled != 0 || resp.PositionsClosed != 0 || resp.Errors != 0 {
		t.Errorf("expected an all-zero no-op result, got cancelled=%d closed=%d errors=%d",
			resp.OrdersCancelled, resp.PositionsClosed, resp.Errors)
	}

	// The single most consequential action in the app must leave an audit
	// trail even when it turns out to be a no-op -- explainability
	// (CLAUDE.md) doesn't get to be conditional on there being something to
	// explain.
	targetUUID, _ := uuid.Parse(targetUserID)
	var entries []models.AuditLog
	if err := db.Where("target_type = ? AND target_id = ?", "user", targetUUID.String()).Find(&entries).Error; err != nil {
		t.Fatalf("failed to query audit log: %v", err)
	}
	found := false
	for _, e := range entries {
		if e.Action == "admin.trading.flatten_all" {
			found = true
			if e.ActorRole != "admin" {
				t.Errorf("audit entry ActorRole = %q, want admin", e.ActorRole)
			}
		}
	}
	if !found {
		t.Error("no admin.trading.flatten_all audit entry was recorded")
	}
}

func TestFlattenAllSkipsStubBrokerConnections(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	adminToken, _ := adminTokenFor(t, r, "flatten-stub-admin@example.com")
	_, targetUserID := testutil.RegisterAndLogin(t, r, "flatten-stub-target@example.com", "correct-horse-battery-staple")
	targetUUID, _ := uuid.Parse(targetUserID)

	// "zerodha" has no real adapter -- broker.RegisterStubs() at startup
	// registers it as a stub whose every operation is ErrNotImplemented.
	// Flatten must recognize and skip it rather than trying (and failing
	// loudly on) a broker that was never going to place a real order.
	conn := models.BrokerConnection{ID: uuid.New(), UserID: targetUUID, Broker: "zerodha", Status: "connected"}
	if err := db.Create(&conn).Error; err != nil {
		t.Fatalf("failed to seed stub broker connection: %v", err)
	}

	var resp struct {
		Connections []struct {
			Broker  string `json:"broker"`
			Skipped string `json:"skipped"`
		} `json:"connections"`
		Errors int `json:"errors"`
	}
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/users/"+targetUserID+"/flatten",
		map[string]any{"confirm": "FLATTEN ALL POSITIONS"}, adminToken, &resp)

	if w.Code != http.StatusOK {
		t.Fatalf("flatten-all against a stub broker connection: status = %d, want 200, body: %s", w.Code, w.Body.String())
	}
	if resp.Errors != 0 {
		t.Errorf("errors = %d, want 0 -- a stub connection should be skipped, not treated as a failure", resp.Errors)
	}
	if len(resp.Connections) != 1 || resp.Connections[0].Skipped == "" {
		t.Errorf("expected the stub connection to be reported as skipped, got: %+v", resp.Connections)
	}
}
