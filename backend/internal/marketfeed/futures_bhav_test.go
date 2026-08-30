package marketfeed

import (
	"archive/zip"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func zipCSV(t *testing.T, name, csv string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(csv)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

const udiffCSV = `TradDt,BizDt,Sgmt,Src,FinInstrmTp,FinInstrmId,ISIN,TckrSymb,SctySrs,XpryDt,FininstrmActlXpryDt,StrkPric,OptnTp,FinInstrmNm,OpnPric,HghPric,LwPric,ClsPric,LastPric,PrvsClsgPric,UndrlygPric,SttlmPric,OpnIntrst,ChngInOpnIntrst,TtlTradgVol,TtlTrfVal,TtlNbOfTxsExctd,SsnId,NewBrdLotQty,Rmks,Rsvd1,Rsvd2,Rsvd3,Rsvd4
2025-01-15,2025-01-15,FO,NSE,STF,55001,INE002A01018,RELIANCE,,2025-01-30,2025-01-30,0,,RELIANCE-Jan2025,1240,1258,1236,1250.5,1251,1239,1249,1251.25,4200000,10000,3100000,3.8e9,52000,F1,500,,,,,
2025-01-15,2025-01-15,FO,NSE,STF,55002,INE002A01018,RELIANCE,,2025-02-27,2025-02-27,0,,RELIANCE-Feb2025,1246,1264,1242,1256.5,1257,1245,1249,1257.30,900000,5000,410000,5.1e8,9000,F1,500,,,,,
2025-01-15,2025-01-15,FO,NSE,IDF,88001,,NIFTY,,2025-01-30,2025-01-30,0,,NIFTY-Jan2025,23000,23100,22950,23050,23051,22980,0,23055,12000000,1000,900000,2.0e10,120000,F1,25,,,,,
2025-01-15,2025-01-15,FO,NSE,STO,55010,INE002A01018,RELIANCE,,2025-01-30,2025-01-30,1250,CE,RELIANCE-CE-1250,20,25,18,22,22,21,1249,22,300000,2000,150000,1.0e8,4000,F1,500,,,,,
2025-01-15,2025-01-15,FO,NSE,STF,55003,INE467B01029,TCS,,2025-01-30,2025-01-30,0,,TCS-Jan2025,4100,4140,4085,4120,4121,4098,4119,4121.10,1600000,3000,700000,2.9e9,20000,F1,175,,,,,
`

const legacyCSV = `INSTRUMENT,SYMBOL,EXPIRY_DT,STRIKE_PR,OPTION_TYP,OPEN,HIGH,LOW,CLOSE,SETTLE_PR,CONTRACTS,VAL_INLAKH,OPEN_INT,CHG_IN_OI,TIMESTAMP
FUTSTK,RELIANCE,30-JAN-2020,0,XX,1500,1520,1495,1512.5,1513.00,50000,7500,4000000,10000,15-JAN-2020
FUTSTK,RELIANCE,27-FEB-2020,0,XX,1505,1525,1500,1518.5,1519.00,12000,1800,900000,5000,15-JAN-2020
FUTIDX,NIFTY,30-JAN-2020,0,XX,12000,12100,11950,12050,12055,60000,7.2e6,10000000,1000,15-JAN-2020
OPTSTK,RELIANCE,30-JAN-2020,1500,CE,20,26,18,24,24,4000,60,300000,2000,15-JAN-2020
`

func testArchiveServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/content/fo/BhavCopy_NSE_FO_0_0_0_20250115_F_0000.csv.zip"):
			w.Write(zipCSV(t, "BhavCopy_NSE_FO_0_0_0_20250115_F_0000.csv", udiffCSV))
		case strings.Contains(r.URL.Path, "/content/historical/DERIVATIVES/2020/JAN/fo15JAN2020bhav.csv.zip"):
			w.Write(zipCSV(t, "fo15JAN2020bhav.csv", legacyCSV))
		default:
			http.NotFound(w, r)
		}
	}))
	orig := nseArchiveBase
	nseArchiveBase = srv.URL
	t.Cleanup(func() { nseArchiveBase = orig; srv.Close() })
	return srv
}

func TestFetchFOBhavcopyUDiFF(t *testing.T) {
	testArchiveServer(t)
	rows, err := FetchFOBhavcopy(context.Background(), nil, fday("2025-01-15"))
	if err != nil {
		t.Fatal(err)
	}
	// Only STF rows: 2 RELIANCE + 1 TCS. IDF/STO dropped.
	if len(rows) != 3 {
		t.Fatalf("got %d rows, want 3 (STF only): %+v", len(rows), rows)
	}
	var relJan *FORow
	for i := range rows {
		if rows[i].Underlying == "RELIANCE" && rows[i].Expiry.Equal(istDay(fday("2025-01-30"))) {
			relJan = &rows[i]
		}
	}
	if relJan == nil {
		t.Fatal("RELIANCE Jan contract not parsed")
	}
	if relJan.Settle != 1251.25 {
		t.Errorf("settle = %v, want 1251.25", relJan.Settle)
	}
	if relJan.LotSize != 500 {
		t.Errorf("lot size = %v, want 500", relJan.LotSize)
	}
	if relJan.OpenInterest != 4200000 {
		t.Errorf("OI = %v, want 4200000", relJan.OpenInterest)
	}
}

func TestFetchFOBhavcopyLegacyFallback(t *testing.T) {
	testArchiveServer(t)
	// 2020 date -> UDiFF URL 404s, legacy URL serves.
	rows, err := FetchFOBhavcopy(context.Background(), nil, fday("2020-01-15"))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 { // 2 FUTSTK RELIANCE rows; FUTIDX/OPTSTK dropped
		t.Fatalf("got %d rows, want 2: %+v", len(rows), rows)
	}
	if rows[0].Underlying != "RELIANCE" {
		t.Errorf("underlying = %q", rows[0].Underlying)
	}
	if rows[0].LotSize != 0 {
		t.Errorf("legacy lot size should be 0 (no column), got %v", rows[0].LotSize)
	}
	if rows[0].Settle != 1513.00 && rows[1].Settle != 1513.00 {
		t.Errorf("neither row has the Jan settle 1513.00: %+v", rows)
	}
}

func TestFetchFOBhavcopyMissing(t *testing.T) {
	testArchiveServer(t)
	_, err := FetchFOBhavcopy(context.Background(), nil, fday("2025-06-01"))
	if err == nil {
		t.Fatal("expected an error for a date with no bhavcopy")
	}
}

func TestParseAnyDate(t *testing.T) {
	cases := map[string]string{
		"2025-01-30":  "2025-01-30",
		"30-Jan-2025": "2025-01-30",
		"30-JAN-2025": "2025-01-30",
		"30/01/2025":  "2025-01-30",
	}
	for in, want := range cases {
		got, ok := parseAnyDate(in)
		if !ok || got.Format("2006-01-02") != want {
			t.Errorf("parseAnyDate(%q) = %v, %v; want %s", in, got, ok, want)
		}
	}
	if _, ok := parseAnyDate("not a date"); ok {
		t.Error("parseAnyDate accepted garbage")
	}
}
