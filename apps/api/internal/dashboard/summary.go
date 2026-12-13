package dashboard

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/iYok2000/gybyte/apps/api/internal/audit"
	"github.com/iYok2000/gybyte/apps/api/internal/auth"
	"github.com/iYok2000/gybyte/apps/api/internal/dbx"
	"github.com/iYok2000/gybyte/apps/api/internal/ledger"
)

type houseStatus struct {
	HouseID    string `json:"house_id"`
	HouseNo    string `json:"house_no"`
	OwnerName  string `json:"owner_name"`
	AmountDue  string `json:"amount_due"`
	AmountPaid string `json:"amount_paid"`
	DueStatus  string `json:"due_status"` // unpaid | partial | paid | waived | none
	// green = paid/waived, yellow = partial, red = unpaid or no due generated yet
	Color string `json:"color"`
}

// summary: GET /villages/:id/summary?period=YYYY-MM
func (h *Handler) summary(c *gin.Context) {
	v := village(c)
	period, err := parsePeriod(c, v)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	ctx := c.Request.Context()
	rows, err := h.db.Query(ctx, `
		SELECT h.id, h.house_no, COALESCE(h.owner_name, ''),
		       COALESCE((d.amount_due * 100)::bigint, 0), COALESCE((d.amount_paid * 100)::bigint, 0),
		       COALESCE(d.status, 'none')
		FROM houses h
		LEFT JOIN monthly_dues d ON d.village_id = h.village_id AND d.house_id = h.id AND d.period = $2
		WHERE h.village_id = $1 AND h.status = 'active'
		ORDER BY length(h.house_no_key), h.house_no_key`, v.ID, period)
	if err != nil {
		h.internal(c, err)
		return
	}
	defer rows.Close()

	out := []houseStatus{}
	var totalDue, totalPaid int64
	counts := map[string]int{"green": 0, "yellow": 0, "red": 0}
	for rows.Next() {
		var s houseStatus
		var due, paid int64
		if err := rows.Scan(&s.HouseID, &s.HouseNo, &s.OwnerName, &due, &paid, &s.DueStatus); err != nil {
			h.internal(c, err)
			return
		}
		s.AmountDue, s.AmountPaid = baht(due), baht(paid)
		switch s.DueStatus {
		case "paid", "waived":
			s.Color = "green"
		case "partial":
			s.Color = "yellow"
		default:
			s.Color = "red"
		}
		counts[s.Color]++
		totalDue += due
		totalPaid += paid
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		h.internal(c, err)
		return
	}

	var queueOpen int
	if err := h.db.QueryRow(ctx, `SELECT count(*) FROM slip_transactions
		WHERE village_id = $1 AND match_status IN ('PENDING_HOUSE', 'NEEDS_REVIEW')`, v.ID).Scan(&queueOpen); err != nil {
		h.internal(c, err)
		return
	}
	usage, err := h.quota.Usage(ctx, v)
	if err != nil {
		h.internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"village":      gin.H{"id": v.ID, "name": v.Name, "code": v.Code, "role": c.GetString(ctxRole)},
		"period":       period.Format("2006-01"),
		"houses":       out,
		"counts":       counts,
		"total_due":    baht(totalDue),
		"total_paid":   baht(totalPaid),
		"review_queue": queueOpen,
		"reply_quota":  usage,
	})
}

// generateDues: POST /villages/:id/dues/generate {"period":"YYYY-MM"}
func (h *Handler) generateDues(c *gin.Context) {
	v := village(c)
	var req struct {
		Period string `json:"period" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "period is required"})
		return
	}
	c.Request.URL.RawQuery = "period=" + req.Period
	period, err := parsePeriod(c, v)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	u := auth.CurrentUser(c)
	var created int
	err = dbx.InTx(c.Request.Context(), h.db, func(tx pgx.Tx) error {
		n, err := ledger.GenerateDues(c.Request.Context(), tx, v.ID, period)
		if err != nil {
			return err
		}
		created = n
		return audit.Log(c.Request.Context(), tx, audit.Entry{
			OrganizationID: v.OrganizationID, VillageID: &v.ID, ActorUserID: &u.ID, Action: "dues.generate",
			EntityType: "village", EntityID: v.ID, Metadata: map[string]any{"period": req.Period, "created": n}, IP: c.ClientIP(),
		})
	})
	if err != nil {
		h.internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"created": created})
}
