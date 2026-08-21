package integration

import (
	"net/http"
	"strings"
	"testing"

	"flowtrade/internal/models"
	"flowtrade/test/testutil"

	"github.com/google/uuid"
)

type auditLogRow struct {
	ID         string `json:"id"`
	Action     string `json:"action"`
	TargetType string `json:"target_type"`
	TargetID   string `json:"target_id"`
}

// TestAuditLogListNeedsAdminScopeExportNeedsPlatformAdmin confirms the
// two-tier split: viewing needs any admin scope, exporting needs
// platform_admin -- the same split ListKYCSubmissions' masked view vs.
// nothing-closer-to-a-raw-export already establishes.
func TestAuditLogListNeedsAdminScopeExportNeedsPlatformAdmin(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	narrowToken, _ := adminTokenForScope(t, r, "audit-narrow-"+uuid.NewString()[:8]+"@example.com", "customer_support")

	wList := testutil.DoJSON(t, r, http.MethodGet, "/api/admin/audit-log", nil, narrowToken, nil)
	if wList.Code != http.StatusOK {
		t.Errorf("customer_support list audit log: status = %d, want 200", wList.Code)
	}

	wExport := testutil.DoJSON(t, r, http.MethodGet, "/api/admin/audit-log/export", nil, narrowToken, nil)
	if wExport.Code != http.StatusForbidden {
		t.Errorf("customer_support export audit log: status = %d, want 403", wExport.Code)
	}

	wideToken, _ := adminTokenForScope(t, r, "audit-wide-"+uuid.NewString()[:8]+"@example.com", "platform_admin")
	wExportWide := testutil.DoJSON(t, r, http.MethodGet, "/api/admin/audit-log/export", nil, wideToken, nil)
	if wExportWide.Code != http.StatusOK {
		t.Errorf("platform_admin export audit log: status = %d, want 200, body: %s", wExportWide.Code, wExportWide.Body.String())
	}
}

// TestAuditLogFiltersByAction confirms the action filter narrows results --
// seeds two distinctly-actioned rows and checks only the matching one comes
// back.
func TestAuditLogFiltersByAction(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	adminToken, adminID := adminTokenFor(t, r, "audit-filter-"+uuid.NewString()[:8]+"@example.com")

	uniqueAction := "test.audit_filter." + uuid.NewString()[:8]
	adminUUID, err := uuid.Parse(adminID)
	if err != nil {
		t.Fatalf("parse admin id: %v", err)
	}
	rows := []models.AuditLog{
		{ID: uuid.New(), ActorUserID: &adminUUID, Action: uniqueAction, TargetType: "test", TargetID: "1", Before: "{}", After: "{}"},
		{ID: uuid.New(), ActorUserID: &adminUUID, Action: "test.audit_filter.other", TargetType: "test", TargetID: "2", Before: "{}", After: "{}"},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatalf("seed audit rows: %v", err)
	}

	var got []auditLogRow
	wFiltered := testutil.DoJSON(t, r, http.MethodGet, "/api/admin/audit-log?action="+uniqueAction, nil, adminToken, &got)
	if wFiltered.Code != http.StatusOK {
		t.Fatalf("list filtered: status = %d, want 200, body: %s", wFiltered.Code, wFiltered.Body.String())
	}
	if len(got) != 1 {
		t.Fatalf("expected exactly 1 row for action %q, got %d", uniqueAction, len(got))
	}
	if got[0].Action != uniqueAction {
		t.Errorf("returned row action = %q, want %q", got[0].Action, uniqueAction)
	}
}

// TestExportAuditLogReturnsCSV confirms the export response is a real CSV
// download (headers + content), not a JSON body.
func TestExportAuditLogReturnsCSV(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	adminToken, _ := adminTokenFor(t, r, "audit-csv-"+uuid.NewString()[:8]+"@example.com")

	w := testutil.DoJSON(t, r, http.MethodGet, "/api/admin/audit-log/export", nil, adminToken, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("export: status = %d, want 200, body: %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Errorf("Content-Type = %q, want text/csv", ct)
	}
	if cd := w.Header().Get("Content-Disposition"); !strings.Contains(cd, "attachment") {
		t.Errorf("Content-Disposition = %q, want an attachment", cd)
	}
	if !strings.HasPrefix(w.Body.String(), "id,created_at,actor_user_id") {
		t.Errorf("CSV body doesn't start with the expected header row, got: %q", w.Body.String()[:min(80, w.Body.Len())])
	}
	// The export call itself should be audit-logged -- "who pulled the
	// audit trail" matters the same way everything else here does. Fetch
	// the most recent row for this action and confirm one exists.
	var exportRows []auditLogRow
	wCheck := testutil.DoJSON(t, r, http.MethodGet, "/api/admin/audit-log?action=admin.audit_log.export", nil, adminToken, &exportRows)
	if wCheck.Code != http.StatusOK {
		t.Fatalf("list export actions: status = %d, want 200", wCheck.Code)
	}
	if len(exportRows) == 0 {
		t.Error("expected at least one admin.audit_log.export row after calling the export endpoint")
	}
}
