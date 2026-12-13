package dashboard

import (
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/iYok2000/gybyte/apps/api/internal/audit"
	"github.com/iYok2000/gybyte/apps/api/internal/auth"
	"github.com/iYok2000/gybyte/apps/api/internal/dbx"
	"github.com/iYok2000/gybyte/apps/api/internal/ledger"
	"github.com/iYok2000/gybyte/apps/api/internal/matching"
	"github.com/iYok2000/gybyte/apps/api/internal/reconcile"
)

type queueItem struct {
	ID            string     `json:"id"`
	MatchStatus   string     `json:"match_status"`
	VerifyStatus  string     `json:"verify_status"`
	ReviewReason  string     `json:"review_reason"`
	Amount        string     `json:"amount"`
	TransferredAt *time.Time `json:"transferred_at"`
	ReceivedAt    time.Time  `json:"received_at"`
	SenderName    string     `json:"sender_name"`
	SenderBank    string     `json:"sender_bank"`
	TransRef      string     `json:"trans_ref"`
	AskedAt       *time.Time `json:"asked_at"`
	QuoteToken    string     `json:"quote_token"`
	HasLineUser   bool       `json:"has_line_user"`
	ImageURL      string     `json:"image_url"`
	Resolvable    bool       `json:"resolvable"`
}

// reviewQueue: GET /villages/:id/review-queue?status=open|rejected
func (h *Handler) reviewQueue(c *gin.Context) {
	v := village(c)
	statuses := []string{reconcile.StatusPendingHouse, reconcile.StatusNeedsReview}
	if c.Query("status") == "rejected" {
		statuses = []string{reconcile.StatusRejected}
	}
	ctx := c.Request.Context()
	rows, err := h.db.Query(ctx, `
		SELECT id, match_status, verify_status, COALESCE(review_reason, ''), COALESCE((amount * 100)::bigint, 0),
		       transferred_at, event_timestamp, sender_name_enc, COALESCE(sender_bank_code, ''), COALESCE(trans_ref, ''),
		       asked_at, COALESCE(quote_token, ''), line_user_id IS NOT NULL, storage_key
		FROM slip_transactions
		WHERE village_id = $1 AND match_status = ANY($2)
		ORDER BY event_timestamp DESC
		LIMIT 200`, v.ID, statuses)
	if err != nil {
		h.internal(c, err)
		return
	}
	defer rows.Close()
	out := []queueItem{}
	for rows.Next() {
		var (
			it      queueItem
			amount  int64
			nameEnc []byte
			key     string
		)
		if err := rows.Scan(&it.ID, &it.MatchStatus, &it.VerifyStatus, &it.ReviewReason, &amount, &it.TransferredAt,
			&it.ReceivedAt, &nameEnc, &it.SenderBank, &it.TransRef, &it.AskedAt, &it.QuoteToken, &it.HasLineUser, &key); err != nil {
			h.internal(c, err)
			return
		}
		it.Amount = baht(amount)
		if len(nameEnc) > 0 {
			if name, err := h.cipher.DecryptString(nameEnc); err == nil {
				it.SenderName = name
			}
		}
		if u, err := h.store.PresignGet(ctx, key, 10*time.Minute); err == nil {
			it.ImageURL = u
		}
		it.Resolvable = it.VerifyStatus == "verified" && it.MatchStatus != reconcile.StatusRejected
		out = append(out, it)
	}
	c.JSON(http.StatusOK, gin.H{"items": out})
}

type resolveRequest struct {
	Allocations []struct {
		HouseID string  `json:"house_id" binding:"required,uuid"`
		Amount  *string `json:"amount"` // optional "1500.00"; required when more than one house
	} `json:"allocations" binding:"required,min=1,max=20,dive"`
	SaveLineUserAlias   bool `json:"save_line_user_alias"`
	SaveSenderNameAlias bool `json:"save_sender_name_alias"`
}

// resolveSlip: POST /villages/:id/slips/:slipId/resolve
// Binds a Yellow Queue slip to one or more houses and optionally saves alias memory.
func (h *Handler) resolveSlip(c *gin.Context) {
	v := village(c)
	slipID := c.Param("slipId")
	if !uuidRe.MatchString(slipID) {
		c.JSON(http.StatusNotFound, gin.H{"error": "not_found"})
		return
	}
	var req resolveRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_request"})
		return
	}
	ids := make([]string, 0, len(req.Allocations))
	amounts := map[string]dbx.Satang{}
	for _, a := range req.Allocations {
		ids = append(ids, a.HouseID)
		if a.Amount != nil {
			s, err := parseBaht(*a.Amount)
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "invalid amount"})
				return
			}
			amounts[a.HouseID] = s
		}
	}
	if len(ids) > 1 && len(amounts) != len(ids) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "amount is required for every house when splitting"})
		return
	}
	if len(ids) == 1 {
		amounts = nil
	}

	u := auth.CurrentUser(c)
	ctx := c.Request.Context()
	var result reconcile.Result
	err := dbx.InTx(ctx, h.db, func(tx pgx.Tx) error {
		sl, err := reconcile.Lock(ctx, tx, v.ID, slipID)
		if err != nil {
			return err
		}
		houses, err := reconcile.HousesByID(ctx, tx, v.ID, ids)
		if err != nil {
			return err
		}
		if len(houses) != len(ids) {
			return errUnknownHouse
		}
		result, err = h.reconcile.Finalize(ctx, tx, v, sl, houses, matching.LayerAdmin, &u.ID, amounts,
			reconcile.Learn{LineUser: req.SaveLineUserAlias, SenderName: req.SaveSenderNameAlias})
		if err != nil {
			return err
		}
		if result.Status != reconcile.StatusMatched {
			return ledger.ErrSplitMismatch
		}
		return audit.Log(ctx, tx, audit.Entry{
			OrganizationID: v.OrganizationID, VillageID: &v.ID, ActorUserID: &u.ID, Action: "slip.resolve",
			EntityType: "slip_transaction", EntityID: slipID, IP: c.ClientIP(),
			Metadata: map[string]any{"houses": ids, "save_line_user_alias": req.SaveLineUserAlias,
				"save_sender_name_alias": req.SaveSenderNameAlias},
		})
	})
	switch {
	case err == nil:
		c.JSON(http.StatusOK, gin.H{"status": result.Status, "allocations": len(result.Allocations)})
	case dbx.IsNoRows(err), errors.Is(err, errUnknownHouse):
		c.JSON(http.StatusNotFound, gin.H{"error": "not_found"})
	case errors.Is(err, reconcile.ErrNotOpen):
		c.JSON(http.StatusConflict, gin.H{"error": "slip_not_open"})
	case errors.Is(err, ledger.ErrSplitMismatch):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "split_amount_mismatch"})
	default:
		h.internal(c, err)
	}
}

var errUnknownHouse = errors.New("unknown house")

// rejectSlip: POST /villages/:id/slips/:slipId/reject {"reason": "..."}
func (h *Handler) rejectSlip(c *gin.Context) {
	v := village(c)
	slipID := c.Param("slipId")
	if !uuidRe.MatchString(slipID) {
		c.JSON(http.StatusNotFound, gin.H{"error": "not_found"})
		return
	}
	var req struct {
		Reason string `json:"reason" binding:"required,max=200"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "reason is required"})
		return
	}
	u := auth.CurrentUser(c)
	ctx := c.Request.Context()
	err := dbx.InTx(ctx, h.db, func(tx pgx.Tx) error {
		sl, err := reconcile.Lock(ctx, tx, v.ID, slipID)
		if err != nil {
			return err
		}
		if sl.MatchStatus != reconcile.StatusPendingHouse && sl.MatchStatus != reconcile.StatusNeedsReview {
			return reconcile.ErrNotOpen
		}
		if _, err := tx.Exec(ctx, `UPDATE slip_transactions SET match_status = 'REJECTED', review_reason = $2,
			resolved_by = $3 WHERE id = $1`, slipID, "admin: "+req.Reason, u.ID); err != nil {
			return err
		}
		return audit.Log(ctx, tx, audit.Entry{
			OrganizationID: v.OrganizationID, VillageID: &v.ID, ActorUserID: &u.ID, Action: "slip.reject",
			EntityType: "slip_transaction", EntityID: slipID, Metadata: map[string]any{"reason": req.Reason}, IP: c.ClientIP(),
		})
	})
	switch {
	case err == nil:
		c.Status(http.StatusNoContent)
	case dbx.IsNoRows(err):
		c.JSON(http.StatusNotFound, gin.H{"error": "not_found"})
	case errors.Is(err, reconcile.ErrNotOpen):
		c.JSON(http.StatusConflict, gin.H{"error": "slip_not_open"})
	default:
		h.internal(c, err)
	}
}
