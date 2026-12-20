// Package tally talks to Tally's HTTP interface. It only ever reads.
package tally

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// VoucherFields are the voucher fields requested from Tally, including the nested ledger and stock lines.
var VoucherFields = strings.Join([]string{
	"Date", "VoucherTypeName", "VoucherNumber", "GUID", "PartyLedgerName", "Narration", "Reference", "IsCancelled", "IsOptional",
	"AllLedgerEntries.LedgerName", "AllLedgerEntries.Amount", "AllLedgerEntries.IsDeemedPositive",
	"AllInventoryEntries.StockItemName", "AllInventoryEntries.ActualQty", "AllInventoryEntries.BilledQty", "AllInventoryEntries.Amount",
	"AllInventoryEntries.IsDeemedPositive", "AllInventoryEntries.GodownName",
	"AllInventoryEntries.AccountingAllocations.LedgerName", "AllInventoryEntries.AccountingAllocations.Amount",
}, ",")

// Master is a ledger or group name with its parent group (nil for a top-level group).
type Master struct {
	Name   string  `json:"name"`
	Parent *string `json:"parent"`
}

// Masters are the groups and ledgers of the company.
type Masters struct {
	Groups  []Master `json:"groups"`
	Ledgers []Master `json:"ledgers"`
}

// Collection builds an export request for a Tally collection. from and to (yyyy-mm-dd) are optional.
func Collection(id, typ, fetch, from, to string) string {
	dates := ""
	if from != "" {
		dates = "<SVFROMDATE>" + compact(from) + "</SVFROMDATE><SVTODATE>" + compact(to) + "</SVTODATE>"
	}
	return fmt.Sprintf(`<ENVELOPE><HEADER><VERSION>1</VERSION><TALLYREQUEST>Export</TALLYREQUEST><TYPE>Collection</TYPE><ID>%s</ID></HEADER>`+
		`<BODY><DESC><STATICVARIABLES><SVEXPORTFORMAT>$$SysName:XML</SVEXPORTFORMAT>%s</STATICVARIABLES>`+
		`<TDL><TDLMESSAGE><COLLECTION NAME="%s"><TYPE>%s</TYPE><FETCH>%s</FETCH></COLLECTION></TDLMESSAGE></TDL></DESC></BODY></ENVELOPE>`,
		id, dates, id, typ, fetch)
}

func compact(date string) string { return strings.ReplaceAll(date, "-", "") }

var (
	parentPattern  = regexp.MustCompile(`<PARENT(?: [^>]*)?>([^<]*)</PARENT>`)
	voucherPattern = regexp.MustCompile(`<VOUCHER[ >]`)
	voucherBlock   = regexp.MustCompile(`<VOUCHER[ >][\s\S]*?</VOUCHER>`)
	ledgerLines    = regexp.MustCompile(`<(ALL)?LEDGERENTRIES\.LIST`)
	stockLines     = regexp.MustCompile(`INVENTORYENTRIES`)
	tallyIDs       = regexp.MustCompile(`REMOTEID="|<GUID`)
)

var unescape = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&quot;", `"`, "&apos;", "'", "&amp;", "&")

// ParseMasters reads names and parents out of Tally's live answer: <LEDGER NAME="x"><PARENT TYPE="String">y</PARENT>.
func ParseMasters(xml, tagName string) []Master {
	block := regexp.MustCompile(`<` + tagName + ` NAME="([^"]*)"[^>]*>([\s\S]*?)</` + tagName + `>`)
	rows := []Master{}
	for _, match := range block.FindAllStringSubmatch(xml, -1) {
		name := strings.TrimSpace(unescape.Replace(match[1]))
		if name == "" {
			continue
		}
		var parent *string
		if p := parentPattern.FindStringSubmatch(match[2]); p != nil {
			if value := strings.TrimSpace(unescape.Replace(p[1])); value != "" && value != "Primary" {
				parent = &value
			}
		}
		rows = append(rows, Master{Name: name, Parent: parent})
	}
	return rows
}

// CountVouchers is the number of vouchers in a Tally answer.
func CountVouchers(xml string) int { return len(voucherPattern.FindAllString(xml, -1)) }

// Summary describes how complete the vouchers in a Tally answer look.
type Summary struct {
	Vouchers, WithLedgers, WithStock, WithIDs int
}

// Summarize counts vouchers with ledger entries, stock lines and Tally ids.
func Summarize(xml string) Summary {
	var s Summary
	for _, v := range voucherBlock.FindAllString(xml, -1) {
		s.Vouchers++
		if ledgerLines.MatchString(v) {
			s.WithLedgers++
		}
		if stockLines.MatchString(v) {
			s.WithStock++
		}
		if tallyIDs.MatchString(v) {
			s.WithIDs++
		}
	}
	return s
}

// Months splits from..to (yyyy-mm-dd, inclusive) into calendar months, the first one starting on from.
func Months(from, to string) ([][2]string, error) {
	const layout = "2006-01-02"
	start, err := time.Parse(layout, from)
	if err != nil {
		return nil, fmt.Errorf("bad start date %q", from)
	}
	end, err := time.Parse(layout, to)
	if err != nil {
		return nil, fmt.Errorf("bad end date %q", to)
	}
	var out [][2]string
	for month := time.Date(start.Year(), start.Month(), 1, 0, 0, 0, 0, time.UTC); !month.After(end); month = month.AddDate(0, 1, 0) {
		first := month.Format(layout)
		if len(out) == 0 {
			first = from
		}
		out = append(out, [2]string{first, month.AddDate(0, 1, -1).Format(layout)})
	}
	return out, nil
}
