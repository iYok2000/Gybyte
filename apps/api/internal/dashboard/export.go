package dashboard

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/xuri/excelize/v2"

	"github.com/iYok2000/gybyte/apps/api/internal/audit"
	"github.com/iYok2000/gybyte/apps/api/internal/auth"
	"github.com/iYok2000/gybyte/apps/api/internal/dbx"
)

// exportIncome: GET /villages/:id/reports/income.xlsx?period=YYYY-MM
//
// Sheet "สรุปรายหลัง": every house, its due for the period, amount paid and status.
// Sheet "รายการรับชำระ": every allocation to the period's dues plus slips received in the
// period (by transfer date), including advance payments and credit.
func (h *Handler) exportIncome(c *gin.Context) {
	v := village(c)
	period, err := parsePeriod(c, v)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	ctx := c.Request.Context()
	f := excelize.NewFile()
	defer f.Close()

	const s1, s2 = "สรุปรายหลัง", "รายการรับชำระ"
	if err := f.SetSheetName("Sheet1", s1); err != nil {
		h.internal(c, err)
		return
	}
	if _, err := f.NewSheet(s2); err != nil {
		h.internal(c, err)
		return
	}
	bold, _ := f.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true}})
	money, _ := f.NewStyle(&excelize.Style{NumFmt: 4}) // #,##0.00

	// Sheet 1
	header := []any{"บ้านเลขที่", "เจ้าของ", "ยอดที่ต้องชำระ", "ชำระแล้ว", "คงค้าง", "สถานะ"}
	_ = f.SetSheetRow(s1, "A1", &header)
	_ = f.SetCellStyle(s1, "A1", "F1", bold)
	rows, err := h.db.Query(ctx, `
		SELECT h.house_no, COALESCE(h.owner_name, ''),
		       COALESCE((d.amount_due * 100)::bigint, 0), COALESCE((d.amount_paid * 100)::bigint, 0), COALESCE(d.status, 'none')
		FROM houses h
		LEFT JOIN monthly_dues d ON d.village_id = h.village_id AND d.house_id = h.id AND d.period = $2
		WHERE h.village_id = $1 AND h.status = 'active'
		ORDER BY length(h.house_no_key), h.house_no_key`, v.ID, period)
	if err != nil {
		h.internal(c, err)
		return
	}
	r := 2
	var sumDue, sumPaid int64
	for rows.Next() {
		var houseNo, owner, status string
		var due, paid int64
		if err := rows.Scan(&houseNo, &owner, &due, &paid, &status); err != nil {
			rows.Close()
			h.internal(c, err)
			return
		}
		row := []any{houseNo, owner, float64(due) / 100, float64(paid) / 100, float64(due-paid) / 100, statusTH(status)}
		_ = f.SetSheetRow(s1, fmt.Sprintf("A%d", r), &row)
		sumDue += due
		sumPaid += paid
		r++
	}
	rows.Close()
	total := []any{"รวม", "", float64(sumDue) / 100, float64(sumPaid) / 100, float64(sumDue-sumPaid) / 100, ""}
	_ = f.SetSheetRow(s1, fmt.Sprintf("A%d", r), &total)
	_ = f.SetCellStyle(s1, fmt.Sprintf("A%d", r), fmt.Sprintf("F%d", r), bold)
	_ = f.SetCellStyle(s1, "C2", fmt.Sprintf("E%d", r), money)
	_ = f.SetColWidth(s1, "A", "F", 18)

	// Sheet 2
	header2 := []any{"วันที่โอน", "เลขอ้างอิงธนาคาร", "บ้านเลขที่", "งวด", "ประเภท", "ยอดจัดสรร", "ยอดสลิป", "วิธีจับคู่"}
	_ = f.SetSheetRow(s2, "A1", &header2)
	_ = f.SetCellStyle(s2, "A1", "H1", bold)
	next := period.AddDate(0, 1, 0)
	rows, err = h.db.Query(ctx, `
		SELECT s.transferred_at, COALESCE(s.trans_ref, ''), h.house_no, d.period, a.kind,
		       (a.amount * 100)::bigint, (s.amount * 100)::bigint, COALESCE(s.match_layer, '')
		FROM payment_allocations a
		JOIN slip_transactions s ON s.village_id = a.village_id AND s.id = a.slip_transaction_id
		JOIN houses h ON h.village_id = a.village_id AND h.id = a.house_id
		LEFT JOIN monthly_dues d ON d.village_id = a.village_id AND d.id = a.monthly_due_id
		WHERE a.village_id = $1
		  AND (d.period = $2 OR (s.transferred_at >= $2::date AT TIME ZONE $4 AND s.transferred_at < $3::date AT TIME ZONE $4))
		ORDER BY s.transferred_at, h.house_no_key`, v.ID, period, next, v.Location.String())
	if err != nil {
		h.internal(c, err)
		return
	}
	r = 2
	for rows.Next() {
		var (
			at                     *time.Time
			ref, houseNo, kind, by string
			duePeriod              *time.Time
			amount, slipAmount     int64
		)
		if err := rows.Scan(&at, &ref, &houseNo, &duePeriod, &kind, &amount, &slipAmount, &by); err != nil {
			rows.Close()
			h.internal(c, err)
			return
		}
		when, per := "", ""
		if at != nil {
			when = at.In(v.Location).Format("2006-01-02 15:04")
		}
		if duePeriod != nil {
			per = duePeriod.Format("2006-01")
		}
		kindTH := "ค่าส่วนกลาง"
		if kind == "credit" {
			kindTH = "เงินเกิน (เครดิต)"
		}
		row := []any{when, ref, houseNo, per, kindTH, float64(amount) / 100, float64(slipAmount) / 100, by}
		_ = f.SetSheetRow(s2, fmt.Sprintf("A%d", r), &row)
		r++
	}
	rows.Close()
	if r > 2 {
		_ = f.SetCellStyle(s2, "F2", fmt.Sprintf("G%d", r-1), money)
	}
	_ = f.SetColWidth(s2, "A", "H", 20)

	u := auth.CurrentUser(c)
	_ = audit.Log(ctx, h.db, audit.Entry{OrganizationID: v.OrganizationID, VillageID: &v.ID, ActorUserID: &u.ID,
		Action: "report.export_income", EntityType: "village", EntityID: v.ID,
		Metadata: map[string]any{"period": period.Format("2006-01")}, IP: c.ClientIP()})

	name := fmt.Sprintf("income-%s-%s.xlsx", v.Code, period.Format("2006-01"))
	c.Header("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	c.Header("Content-Disposition", `attachment; filename="`+name+`"`)
	c.Header("Cache-Control", "no-store")
	if err := f.Write(c.Writer); err != nil {
		h.log.Error("write xlsx", "err", err)
	}
}

func statusTH(s string) string {
	switch s {
	case "paid":
		return "ชำระแล้ว"
	case "partial":
		return "ชำระบางส่วน"
	case "waived":
		return "ยกเว้น"
	case "unpaid":
		return "ค้างชำระ"
	default:
		return "ยังไม่ออกยอด"
	}
}

var bahtRe = regexp.MustCompile(`^\d{1,9}(\.\d{1,2})?$`)

func parseBaht(s string) (dbx.Satang, error) {
	s = strings.ReplaceAll(strings.TrimSpace(s), ",", "")
	if !bahtRe.MatchString(s) {
		return 0, errors.New("invalid amount")
	}
	whole, frac, _ := strings.Cut(s, ".")
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, err
	}
	for len(frac) < 2 {
		frac += "0"
	}
	f, _ := strconv.ParseInt(frac, 10, 64)
	return dbx.Satang(w*100 + f), nil
}
