package tally

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func TestParseMasters(t *testing.T) {
	xml := `<ENVELOPE><LEDGER NAME="Cash &amp; Bank" RESERVEDNAME=""><PARENT TYPE="String">Bank Accounts</PARENT></LEDGER>` +
		`<LEDGER NAME="Capital"><PARENT>Primary</PARENT></LEDGER><LEDGER NAME=""><PARENT>x</PARENT></LEDGER></ENVELOPE>`
	rows := ParseMasters(xml, "LEDGER")
	if len(rows) != 2 || rows[0].Name != "Cash & Bank" || rows[0].Parent == nil || *rows[0].Parent != "Bank Accounts" || rows[1].Parent != nil {
		t.Fatalf("unexpected rows %+v", rows)
	}
}

func TestMonths(t *testing.T) {
	got, err := Months("2026-11-15", "2027-01-10")
	if err != nil {
		t.Fatal(err)
	}
	want := [][2]string{{"2026-11-15", "2026-11-30"}, {"2026-12-01", "2026-12-31"}, {"2027-01-01", "2027-01-31"}}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("month %d: got %v want %v", i, got[i], want[i])
		}
	}
	if _, err := Months("soon", "2027-01-10"); err == nil {
		t.Error("a bad date should be rejected")
	}
}

func TestSummarize(t *testing.T) {
	xml := `<VOUCHER REMOTEID="a"><ALLLEDGERENTRIES.LIST/></VOUCHER><VOUCHER><GUID>x</GUID><LEDGERENTRIES.LIST/><ALLINVENTORYENTRIES.LIST/></VOUCHER><VOUCHER></VOUCHER>`
	s := Summarize(xml)
	if s != (Summary{Vouchers: 3, WithLedgers: 2, WithStock: 1, WithIDs: 2}) || CountVouchers(xml) != 3 {
		t.Fatalf("unexpected %+v", s)
	}
}

func TestCollectionAsksForDatesOnlyWhenGiven(t *testing.T) {
	if strings.Contains(Collection("Gs", "Group", "Name", "", ""), "SVFROMDATE") {
		t.Error("masters must not carry dates")
	}
	if !strings.Contains(Collection("Vs", "Voucher", "Date", "2026-12-01", "2026-12-31"), "<SVFROMDATE>20261201</SVFROMDATE><SVTODATE>20261231</SVTODATE>") {
		t.Error("dates must be compact")
	}
}

func TestDecodeText(t *testing.T) {
	units := utf16.Encode([]rune("<ENVELOPE>é</ENVELOPE>"))
	le := []byte{0xFF, 0xFE}
	be := []byte{0xFE, 0xFF}
	plain := []byte{}
	for _, u := range units {
		le = append(le, byte(u), byte(u>>8))
		be = append(be, byte(u>>8), byte(u))
		plain = append(plain, byte(u), byte(u>>8))
	}
	for name, raw := range map[string][]byte{"le": le, "be": be, "no bom": plain, "utf8 bom": append([]byte{0xEF, 0xBB, 0xBF}, "<ENVELOPE>é</ENVELOPE>"...), "utf8": []byte("<ENVELOPE>é</ENVELOPE>")} {
		if got := DecodeText(raw); got != "<ENVELOPE>é</ENVELOPE>" {
			t.Errorf("%s: got %q", name, got)
		}
	}
}

func TestClientRetriesThenSucceeds(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		if calls < 3 {
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("<ENVELOPE/>"))
	}))
	defer server.Close()
	client := &Client{HTTP: server.Client(), Log: func(string, ...any) {}, Sleep: func(context.Context, time.Duration) {}}
	text, err := client.Do(context.Background(), strings.TrimPrefix(server.URL, "http://"), "<x/>", "test")
	if err != nil || text != "<ENVELOPE/>" || calls != 3 {
		t.Fatalf("text=%q err=%v calls=%d", text, err, calls)
	}
}

func TestClientGivesUpAfterThreeTries(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("not xml")) }))
	defer server.Close()
	client := &Client{HTTP: server.Client(), Log: func(string, ...any) {}, Sleep: func(context.Context, time.Duration) {}}
	if _, err := client.Do(context.Background(), strings.TrimPrefix(server.URL, "http://"), "<x/>", "test"); err == nil || !strings.Contains(err.Error(), "not XML") {
		t.Fatalf("want a not-XML error, got %v", err)
	}
}

func TestVoucherFieldsStayWithinWhatTallyAnswers(t *testing.T) {
	for _, risky := range []string{"AccountingAllocations", "IsOptional", "IsCancelled", "BilledQty", "GUID"} {
		if strings.Contains(VoucherFields, risky) {
			t.Errorf("%s made the real Tally drop the connection; keep it out of the voucher request", risky)
		}
	}
}
