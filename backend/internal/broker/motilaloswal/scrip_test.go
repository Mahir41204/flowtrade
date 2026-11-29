package motilaloswal

// In-package (rather than under backend/test/) because the scrip master
// parsing it covers is unexported. The fixture below mirrors Motilal
// Oswal's actual getscripsbyexchangename response, captured live: the bare
// symbol lives in `scripshortname`, `scripname` appends the series
// ("RELIANCE EQ"), `exchange` is a NUMERIC code while `exchangename` holds
// "NSE", and the series code sits in `optiontype`.

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"flowtrade/internal/broker"
)

const scripMasterFixture = `{"status":"SUCCESS","message":"","errorcode":"","data":[
{"exchange":0,"exchangename":"NSE","scripcode":2885,"scripname":"RELIANCE EQ","scripshortname":"RELIANCE","optiontype":"EQ","ticksize":0.01},
{"exchange":0,"exchangename":"NSE","scripcode":13188,"scripname":"RCOM BE","scripshortname":"RCOM","optiontype":"BE"},
{"exchange":0,"exchangename":"NSE","scripcode":9999,"scripname":"DUAL BE","scripshortname":"DUAL","optiontype":"BE"},
{"exchange":0,"exchangename":"NSE","scripcode":1111,"scripname":"DUAL EQ","scripshortname":"DUAL","optiontype":"EQ"},
{"exchange":0,"exchangename":"NSE","scripcode":26038506076,"scripname":"BIGTOKEN EQ","scripshortname":"BIGTOKEN","optiontype":"EQ"}
]}`

func newFixtureClient(t *testing.T, body string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)

	return &Client{
		cfg:        Config{AppKey: "test-key", AppSecret: "test-secret"},
		baseURL:    srv.URL,
		httpClient: srv.Client(),
		scripBy:    map[string]scripEntry{},
	}
}

func TestResolveScrip(t *testing.T) {
	tests := []struct {
		name         string
		symbol       string
		wantToken    string
		wantExchange string
	}{
		// Keying on scripname ("RELIANCE EQ") instead of scripshortname is
		// what made every plain symbol lookup miss.
		{name: "equity symbol resolves", symbol: "RELIANCE", wantToken: "2885", wantExchange: "NSE"},
		// exchange is numeric 0 in the response; exchangename carries "NSE".
		{name: "non-equity series still resolves", symbol: "RCOM", wantToken: "13188", wantExchange: "NSE"},
		// A symbol listed under both series must resolve to the cash-equity
		// one -- a plain "buy DUAL" means EQ, not BE.
		{name: "prefers EQ over BE", symbol: "DUAL", wantToken: "1111", wantExchange: "NSE"},
		// Every JSON number decodes to float64; %v would render this as
		// "2.6038506076e+10", which is useless as a scrip token.
		{name: "large token keeps integer form", symbol: "BIGTOKEN", wantToken: "26038506076", wantExchange: "NSE"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := newFixtureClient(t, scripMasterFixture)
			entry, err := c.resolveScrip(context.Background(), broker.Session{Token: "t"}, tc.symbol)
			if err != nil {
				t.Fatalf("resolveScrip(%q) returned error: %v", tc.symbol, err)
			}
			if entry.SymbolToken != tc.wantToken {
				t.Errorf("token = %q, want %q", entry.SymbolToken, tc.wantToken)
			}
			if entry.Exchange != tc.wantExchange {
				t.Errorf("exchange = %q, want %q", entry.Exchange, tc.wantExchange)
			}
			if tc.symbol == "RELIANCE" && entry.TickSize != 0.01 {
				t.Errorf("tick size = %v, want broker-provided 0.01", entry.TickSize)
			}
		})
	}
}

func TestResolveScripUnknownSymbolErrors(t *testing.T) {
	c := newFixtureClient(t, scripMasterFixture)
	if _, err := c.resolveScrip(context.Background(), broker.Session{Token: "t"}, "NOSUCHSYMBOL"); err == nil {
		t.Fatal("expected an error for a symbol absent from the scrip master, got nil")
	}
}

// doObject must read the login endpoints' top-level token fields: MO returns
// those with no `data` member at all, so data-only parsing fails there with
// "unexpected end of JSON input".
func TestDoObjectFallsBackToEnvelopeTopLevel(t *testing.T) {
	c := newFixtureClient(t, `{"status":"SUCCESS","message":"","errorcode":"","AuthToken":"tok_abc","isAuthTokenVerified":"TRUE"}`)

	obj, err := c.doObject(context.Background(), "/rest/login/v7/authdirectapi", map[string]any{}, nil)
	if err != nil {
		t.Fatalf("doObject returned error: %v", err)
	}
	if got := extractString(obj, "authtoken"); got != "tok_abc" {
		t.Errorf("authtoken = %q, want %q", got, "tok_abc")
	}
}

// Candles must keep only the requested scrip: geteoddatabyexchangename
// ignores scripcode and returns the whole exchange for one date, so parsing
// every row made all symbols share one identical chart. Its values are also
// in rupees, unlike getltpdata's paisa -- no /100 here.
func TestCandlesFiltersToRequestedScripAndKeepsRupees(t *testing.T) {
	const eod = `{"status":"SUCCESS","message":"EOD Data","errorcode":"","data":[
{"exchange":"NSE","scripcode":12465,"open":0,"high":0,"low":0,"close":1013,"volume":0,"date":"24-07-2026","scripshortname":"10CAGL27"},
{"exchange":"NSE","scripcode":2885,"open":1283,"high":1287.3,"low":1268,"close":1272.2,"volume":12580741,"date":"24-07-2026","scripshortname":"RELIANCE"},
{"exchange":"NSE","scripcode":157,"open":7000,"high":7100,"low":6900,"close":7050,"volume":4242,"date":"24-07-2026","scripshortname":"APOLLOHOSP"}
]}`
	// Serve the scrip master first, then the EOD payload, since Candles
	// resolves the symbol before fetching bars.
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		calls++
		if calls == 1 {
			_, _ = io.WriteString(w, scripMasterFixture)
			return
		}
		_, _ = io.WriteString(w, eod)
	}))
	defer srv.Close()

	c := &Client{
		cfg:        Config{AppKey: "k", AppSecret: "s"},
		baseURL:    srv.URL,
		httpClient: srv.Client(),
		scripBy:    map[string]scripEntry{},
	}

	candles, err := c.Candles(context.Background(), broker.Session{Token: "t"}, "RELIANCE", "1day", 60)
	if err != nil {
		t.Fatalf("Candles returned error: %v", err)
	}
	if len(candles) != 1 {
		t.Fatalf("got %d candles, want exactly 1 (only RELIANCE's row)", len(candles))
	}
	got := candles[0]
	if got.Open != 1283 || got.High != 1287.3 || got.Low != 1268 || got.Close != 1272.2 {
		t.Errorf("OHLC = %v/%v/%v/%v, want 1283/1287.3/1268/1272.2 (rupees, not divided by 100)",
			got.Open, got.High, got.Low, got.Close)
	}
	if got.Volume != 12580741 {
		t.Errorf("volume = %d, want 12580741", got.Volume)
	}
}

func TestTokenNumber(t *testing.T) {
	if n, err := (scripEntry{SymbolToken: "2885"}).tokenNumber(); err != nil || n != 2885 {
		t.Errorf("tokenNumber() = %d, %v; want 2885, nil", n, err)
	}
	if _, err := (scripEntry{SymbolToken: "not-a-number"}).tokenNumber(); err == nil {
		t.Error("expected an error for a non-numeric token, got nil")
	}
}

func TestDoObjectPrefersDataObject(t *testing.T) {
	c := newFixtureClient(t, `{"status":"SUCCESS","message":"","errorcode":"","data":{"clientcode":"ABC123"}}`)

	obj, err := c.doObject(context.Background(), "/rest/login/v5/getprofile", map[string]any{}, nil)
	if err != nil {
		t.Fatalf("doObject returned error: %v", err)
	}
	if got := extractString(obj, "clientcode"); got != "ABC123" {
		t.Errorf("clientcode = %q, want %q", got, "ABC123")
	}
}
