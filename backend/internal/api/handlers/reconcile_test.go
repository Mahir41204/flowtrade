package handlers

import "testing"

func TestValidateUnknownSubmissionLink(t *testing.T) {
	tests := []struct {
		name, status, brokerOrderID, evidence string
		wantErr                               bool
	}{
		{"entry unknown with evidence", "submission_unknown", "BRK-42", "visible in broker order book", false},
		{"protective stop unknown", "protection_submission_unknown", "BRK-43", "stop order visible", false},
		{"known status", "traded", "BRK-44", "visible in order book", true},
		{"missing broker order ID", "submission_unknown", " ", "visible in order book", true},
		{"missing evidence", "submission_unknown", "BRK-45", " ", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateUnknownSubmissionLink(tt.status, tt.brokerOrderID, tt.evidence)
			if (err != nil) != tt.wantErr {
				t.Fatalf("validateUnknownSubmissionLink() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestIsUnknownSubmissionStatus(t *testing.T) {
	for _, status := range []string{"submitting", "submission_unknown", "protection_submitting", "protection_submission_unknown"} {
		if !isUnknownSubmissionStatus(status) {
			t.Errorf("isUnknownSubmissionStatus(%q) = false, want true", status)
		}
	}
	for _, status := range []string{"sent", "traded", "protection_resize_unknown", ""} {
		if isUnknownSubmissionStatus(status) {
			t.Errorf("isUnknownSubmissionStatus(%q) = true, want false", status)
		}
	}
}
