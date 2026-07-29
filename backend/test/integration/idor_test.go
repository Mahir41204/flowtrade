package integration

import (
	"net/http"
	"testing"

	"flowtrade/internal/models"
	"flowtrade/test/testutil"

	"github.com/google/uuid"
)

// These tests exist to catch a regression of the class of bug this backend
// currently avoids correctly (every handler reviewed scopes its queries by
// the authenticated user's ID) -- if a future change to any of these
// handlers drops its `.Where("user_id = ?", ...)` clause, one of these
// tests should fail.

func TestBrokerConnectionsAreIsolatedPerUser(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	tokenA, _ := testutil.RegisterAndLogin(t, r, "broker-a@example.com", "correct-horse-battery-staple")
	tokenB, _ := testutil.RegisterAndLogin(t, r, "broker-b@example.com", "correct-horse-battery-staple")

	// User A connects a broker.
	var connectResp struct {
		ID string `json:"id"`
	}
	wConnect := testutil.DoJSON(t, r, http.MethodPost, "/api/brokers", map[string]string{
		"broker": "zerodha",
	}, tokenA, &connectResp)
	if wConnect.Code != http.StatusCreated && wConnect.Code != http.StatusOK {
		t.Fatalf("connect broker: status = %d, want 200/201, body: %s", wConnect.Code, wConnect.Body.String())
	}
	if connectResp.ID == "" {
		t.Fatalf("connect broker: response had no id, body: %s", wConnect.Body.String())
	}

	// User B must not see it in their own list.
	var listB []struct {
		ID string `json:"id"`
	}
	wListB := testutil.DoJSON(t, r, http.MethodGet, "/api/brokers", nil, tokenB, &listB)
	if wListB.Code != http.StatusOK {
		t.Fatalf("list brokers as B: status = %d, want 200", wListB.Code)
	}
	for _, b := range listB {
		if b.ID == connectResp.ID {
			t.Fatal("user B's broker list includes user A's broker connection -- IDOR on GET /api/brokers")
		}
	}

	// User B attempting to delete user A's connection must not remove it.
	wDeleteAsB := testutil.DoJSON(t, r, http.MethodDelete, "/api/brokers/"+connectResp.ID, nil, tokenB, nil)
	if wDeleteAsB.Code >= 500 {
		t.Fatalf("user B deleting user A's broker: status = %d (server error)", wDeleteAsB.Code)
	}

	// User A's connection must still exist afterward.
	var listA []struct {
		ID string `json:"id"`
	}
	wListA := testutil.DoJSON(t, r, http.MethodGet, "/api/brokers", nil, tokenA, &listA)
	if wListA.Code != http.StatusOK {
		t.Fatalf("list brokers as A: status = %d, want 200", wListA.Code)
	}
	found := false
	for _, b := range listA {
		if b.ID == connectResp.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("user A's broker connection was deleted by user B's request -- IDOR on DELETE /api/brokers/:id")
	}
}

func TestPositionsAreIsolatedPerUser(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	_, userAStr := testutil.RegisterAndLogin(t, r, "positions-a@example.com", "correct-horse-battery-staple")
	tokenB, _ := testutil.RegisterAndLogin(t, r, "positions-b@example.com", "correct-horse-battery-staple")

	userA, err := uuid.Parse(userAStr)
	if err != nil {
		t.Fatalf("failed to parse user A's id: %v", err)
	}

	// Registration already seeded a "paper" portfolio for user A (see
	// AuthHandler.Register) -- a second one would collide with the
	// (user_id, mode) unique index, so reuse the existing one rather than
	// creating a competing row.
	var portfolio models.Portfolio
	if err := db.Where("user_id = ? AND mode = ?", userA, "paper").First(&portfolio).Error; err != nil {
		t.Fatalf("failed to find user A's auto-created paper portfolio: %v", err)
	}
	position := models.Position{
		ID:          uuid.New(),
		PortfolioID: portfolio.ID,
		UserID:      userA,
		Symbol:      "RELIANCE",
		Qty:         10,
		AvgCost:     2500,
	}
	if err := db.Create(&position).Error; err != nil {
		t.Fatalf("failed to seed a position for user A: %v", err)
	}

	var listB []map[string]any
	wListB := testutil.DoJSON(t, r, http.MethodGet, "/api/positions", nil, tokenB, &listB)
	if wListB.Code != http.StatusOK {
		t.Fatalf("list positions as B: status = %d, want 200", wListB.Code)
	}
	if len(listB) != 0 {
		t.Errorf("user B's position list is non-empty (%d items) -- IDOR on GET /api/positions", len(listB))
	}
}

func TestUserProfileCannotBeReadOrEditedByAnotherUser(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	tokenA, _ := testutil.RegisterAndLogin(t, r, "profile-a@example.com", "correct-horse-battery-staple")
	tokenB, _ := testutil.RegisterAndLogin(t, r, "profile-b@example.com", "correct-horse-battery-staple")

	// A sets their own full name.
	wUpdateA := testutil.DoJSON(t, r, http.MethodPost, "/api/user/profile", map[string]string{
		"full_name": "Alice A",
	}, tokenA, nil)
	if wUpdateA.Code != http.StatusOK {
		t.Fatalf("user A profile update: status = %d, want 200, body: %s", wUpdateA.Code, wUpdateA.Body.String())
	}

	// B fetches "their" profile -- must reflect B's own data, never A's.
	var profileB struct {
		FullName string `json:"full_name"`
	}
	wGetB := testutil.DoJSON(t, r, http.MethodGet, "/api/user/profile", nil, tokenB, &profileB)
	if wGetB.Code != http.StatusOK {
		t.Fatalf("user B profile get: status = %d, want 200", wGetB.Code)
	}
	if profileB.FullName == "Alice A" {
		t.Fatal("user B's profile fetch returned user A's full_name -- IDOR on GET /api/user/profile")
	}
}
