package worker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/hibiken/asynq"

	"github.com/iYok2000/gybyte/apps/api/internal/dbx"
	"github.com/iYok2000/gybyte/apps/api/internal/line"
	"github.com/iYok2000/gybyte/apps/api/internal/matching"
	"github.com/iYok2000/gybyte/apps/api/internal/reconcile"
	"github.com/iYok2000/gybyte/apps/api/internal/secure"
	"github.com/iYok2000/gybyte/apps/api/internal/slip"
	"github.com/iYok2000/gybyte/apps/api/internal/storage"
	"github.com/iYok2000/gybyte/apps/api/internal/tasks"
	"github.com/iYok2000/gybyte/apps/api/internal/tenant"
)

const (
	msgDuplicate    = "⚠️ สลิปนี้เคยส่งและบันทึกในระบบแล้วครับ หากเป็นการโอนใหม่ รบกวนส่งสลิปของรายการใหม่ครับ"
	msgNotFound     = "⚠️ ตรวจสอบสลิปนี้กับธนาคารไม่พบรายการครับ รบกวนตรวจสอบสลิปอีกครั้ง หรือติดต่อนิติบุคคลครับ"
	msgWrongAccount = "⚠️ ยอดโอนในสลิปนี้ไม่ได้เข้าบัญชีของนิติบุคคลครับ รบกวนตรวจสอบบัญชีปลายทางอีกครั้งครับ"
)

// handleImage is the slip pipeline. It is idempotent per webhook event: the slip row is keyed
// by webhook_event_id, and a retry resumes from the stored verify_status.
func (p *Processor) handleImage(ctx context.Context, t *asynq.Task) error {
	in, err := decode[tasks.Image](t)
	if err != nil {
		return err
	}
	v, ch, err := p.load(ctx, in.VillageID, in.ChannelRowID)
	if err != nil {
		return err
	}

	existing, err := reconcile.ByEvent(ctx, p.DB, in.WebhookEventID)
	if err != nil {
		return err
	}
	var payload string
	slipID := ""
	switch {
	case existing == nil:
		payload, slipID, err = p.captureSlip(ctx, v, in)
		if errors.Is(err, slip.ErrNoQR) {
			p.markEvent(ctx, in.WebhookEventID, "ignored", "no_qr") // not a slip: stay silent, no API cost
			return nil
		}
		if err != nil {
			return err
		}
	case existing.VerifyStatus == "pending" || existing.VerifyStatus == "bank_pending":
		slipID, payload = existing.ID, in.Payload
		if payload == "" {
			return p.needsReview(ctx, in, slipID, "error", "payload_lost")
		}
	default:
		if existing.MatchStatus == reconcile.StatusAwaitingText {
			return p.scheduleMatch(ctx, v, existing.ID, in)
		}
		return nil // already processed
	}

	// Free duplicate check before the paid API call.
	hash := secure.SHA256([]byte(payload))
	if dupID, err := p.findDuplicate(ctx, slipID, hash, slip.TransRefFromPayload(payload)); err != nil {
		return err
	} else if dupID != "" {
		return p.rejectDuplicate(ctx, v, ch, in, slipID, dupID)
	}

	ver, err := p.Verifier.VerifyPayload(ctx, payload, v.Code)
	if err != nil {
		return p.verifyFailed(ctx, v, ch, in, slipID, payload, err)
	}

	bankAccountID, err := p.villageAccount(ctx, v.ID, ver.Matched)
	if err != nil {
		return err
	}
	if err := p.saveVerification(ctx, slipID, ver, bankAccountID); err != nil {
		if dbx.IsUniqueViolation(err, "slip_transactions_trans_ref_key") {
			// The same transfer was saved by a concurrent job (slip posted twice).
			var dupID string
			if err := p.DB.QueryRow(ctx, `SELECT id FROM slip_transactions WHERE trans_ref = $1`, ver.TransRef).Scan(&dupID); err != nil {
				return err
			}
			return p.rejectDuplicate(ctx, v, ch, in, slipID, dupID)
		}
		return err
	}
	if bankAccountID == "" {
		if err := reconcile.SetStatus(ctx, p.DB, slipID, reconcile.StatusRejected, "account_mismatch"); err != nil {
			return err
		}
		p.markEvent(ctx, in.WebhookEventID, "processed", "account_mismatch")
		p.reply(ctx, v, ch, in.ReplyToken, in.Time(), msgWrongAccount, in.QuoteToken)
		return nil
	}
	if ver.ProviderDup {
		// EasySlip has seen this slip on our API key but we have no row for it: our own
		// earlier attempt crashed before saving. Accept it, but keep a trace.
		p.Log.Warn("easyslip duplicate without local row; accepting", "slip", slipID)
	}
	p.markEvent(ctx, in.WebhookEventID, "processed", "")
	return p.scheduleMatch(ctx, v, slipID, in)
}

// captureSlip downloads the image, pre-scans the QR and stores the evidence.
func (p *Processor) captureSlip(ctx context.Context, v *tenant.Village, in tasks.Image) (string, string, error) {
	ch, err := p.Tenants.ChannelByID(ctx, in.ChannelRowID)
	if err != nil {
		return "", "", err
	}
	token, err := p.Line.AccessToken(ctx, ch.Credentials())
	if err != nil {
		return "", "", err
	}
	data, ctype, err := p.Line.Content(ctx, token, in.MessageID)
	if err != nil {
		var ae *line.APIError
		if errors.As(err, &ae) && (ae.Status == http.StatusNotFound || ae.Status == http.StatusGone) {
			p.markEvent(ctx, in.WebhookEventID, "failed", "content_gone")
			return "", "", fmt.Errorf("%w: content gone", asynq.SkipRetry)
		}
		return "", "", err
	}
	payload, err := p.Scanner.Scan(data)
	if err != nil {
		return "", "", err
	}

	key := storage.SlipKey(v.ID, in.Time().In(v.Location), in.MessageID, extension(ctype))
	if err := p.Store.Put(ctx, key, data, ctype); err != nil {
		return "", "", fmt.Errorf("store slip image: %w", err)
	}
	var id string
	err = p.DB.QueryRow(ctx, `
		INSERT INTO slip_transactions (village_id, line_group_id, webhook_event_id, line_message_id, line_user_id,
		                               quote_token, qr_payload_hash, storage_key, event_timestamp)
		VALUES ($1, $2, $3, $4, NULLIF($5, ''), NULLIF($6, ''), $7, $8, $9)
		ON CONFLICT (webhook_event_id) DO UPDATE SET updated_at = now()
		RETURNING id`,
		v.ID, nullable(in.GroupRowID), in.WebhookEventID, in.MessageID, in.UserID, in.QuoteToken,
		secure.SHA256([]byte(payload)), key, in.Time()).Scan(&id)
	if err != nil {
		return "", "", err
	}
	return payload, id, nil
}

func (p *Processor) findDuplicate(ctx context.Context, slipID string, hash []byte, transRef string) (string, error) {
	var id string
	err := p.DB.QueryRow(ctx, `
		SELECT id FROM slip_transactions
		WHERE id <> $1 AND trans_ref IS NOT NULL AND (qr_payload_hash = $2 OR ($3 <> '' AND trans_ref = $3))
		ORDER BY created_at LIMIT 1`, slipID, hash, transRef).Scan(&id)
	if dbx.IsNoRows(err) {
		return "", nil
	}
	return id, err
}

func (p *Processor) rejectDuplicate(ctx context.Context, v *tenant.Village, ch *tenant.Channel, in tasks.Image, slipID, dupID string) error {
	if _, err := p.DB.Exec(ctx, `
		UPDATE slip_transactions
		SET verify_status = 'duplicate', match_status = 'REJECTED', review_reason = 'duplicate_slip', duplicate_of_id = $2
		WHERE id = $1`, slipID, dupID); err != nil {
		return err
	}
	p.markEvent(ctx, in.WebhookEventID, "processed", "duplicate")
	p.reply(ctx, v, ch, in.ReplyToken, in.Time(), msgDuplicate, in.QuoteToken)
	return nil
}

func (p *Processor) verifyFailed(ctx context.Context, v *tenant.Village, ch *tenant.Channel, in tasks.Image,
	slipID, payload string, err error) error {
	var pe *slip.ProviderError
	if !errors.As(err, &pe) {
		return err // network error: retry with asynq backoff
	}
	switch {
	case pe.Fake():
		if _, err := p.DB.Exec(ctx, `UPDATE slip_transactions SET verify_status = 'not_found', match_status = 'REJECTED',
			review_reason = 'slip_not_found' WHERE id = $1`, slipID); err != nil {
			return err
		}
		p.markEvent(ctx, in.WebhookEventID, "processed", "slip_not_found")
		p.reply(ctx, v, ch, in.ReplyToken, in.Time(), msgNotFound, in.QuoteToken)
		return nil

	case pe.Code == slip.CodeSlipPending:
		if in.Attempt < p.Cfg.BankPendingTries {
			if _, err := p.DB.Exec(ctx, `UPDATE slip_transactions SET verify_status = 'bank_pending' WHERE id = $1`, slipID); err != nil {
				return err
			}
			next := in
			next.Attempt++
			next.Payload = payload
			next.ReplyToken = "" // never carry a reply token into a delayed retry
			return p.Queue.Enqueue(ctx, tasks.TypeImage, fmt.Sprintf("%s:retry:%d", in.WebhookEventID, next.Attempt),
				next, asynq.ProcessIn(p.Cfg.BankPendingRetry))
		}
		return p.needsReview(ctx, in, slipID, "bank_pending", "bank_pending_timeout")

	case pe.Retryable():
		return err

	case pe.Code == slip.CodeQuota:
		p.Log.Error("EASYSLIP QUOTA EXCEEDED: slips are queued for manual review")
		return p.needsReview(ctx, in, slipID, "error", "provider_quota_exceeded")

	case pe.Code == slip.CodeSlipExpired:
		return p.needsReview(ctx, in, slipID, "error", "slip_expired")

	default:
		return p.needsReview(ctx, in, slipID, "error", "verify_error:"+strings.ToLower(pe.Code))
	}
}

func (p *Processor) needsReview(ctx context.Context, in tasks.Image, slipID, verifyStatus, reason string) error {
	if _, err := p.DB.Exec(ctx, `UPDATE slip_transactions SET verify_status = $2, match_status = 'NEEDS_REVIEW',
		review_reason = $3 WHERE id = $1`, slipID, verifyStatus, reason); err != nil {
		return err
	}
	p.markEvent(ctx, in.WebhookEventID, "processed", reason)
	return nil
}

// villageAccount returns the village_bank_accounts id that EasySlip matched, or "" when the
// receiver is not an account of this village (including another village's account).
func (p *Processor) villageAccount(ctx context.Context, villageID string, m *slip.MatchedAccount) (string, error) {
	if m == nil || m.BankCode == "" || m.BankNumber == "" {
		return "", nil
	}
	var id string
	err := p.DB.QueryRow(ctx, `SELECT id FROM village_bank_accounts
		WHERE village_id = $1 AND bank_code = $2 AND account_number = $3 AND is_active`,
		villageID, m.BankCode, m.BankNumber).Scan(&id)
	if dbx.IsNoRows(err) {
		return "", nil
	}
	return id, err
}

func (p *Processor) saveVerification(ctx context.Context, slipID string, ver *slip.Verification, bankAccountID string) error {
	var nameEnc, nameHash []byte
	if ver.SenderName != "" {
		enc, err := p.Cipher.EncryptString(ver.SenderName)
		if err != nil {
			return err
		}
		nameEnc = enc
		nameHash = p.Hasher.Sum(matching.NormalizeSenderName(ver.SenderName))
	}
	var transferredAt *time.Time
	if !ver.TransferredAt.IsZero() {
		transferredAt = &ver.TransferredAt
	}
	verifyStatus, matchStatus := "verified", reconcile.StatusAwaitingText
	if bankAccountID == "" {
		verifyStatus, matchStatus = "account_mismatch", reconcile.StatusRejected
	}
	_, err := p.DB.Exec(ctx, `
		UPDATE slip_transactions
		SET trans_ref = $2, amount = $3::numeric, transferred_at = $4, sender_bank_code = NULLIF($5, ''),
		    sender_name_enc = $6, sender_name_hash = $7, sender_account_masked = NULLIF($8, ''),
		    receiver_bank_code = NULLIF($9, ''), receiver_account_masked = NULLIF($10, ''), receiver_name = NULLIF($11, ''),
		    village_bank_account_id = $12, verify_status = $13, match_status = $14, verified_at = now()
		WHERE id = $1`,
		slipID, ver.TransRef, dbx.FromBaht(ver.Amount).String(), transferredAt, ver.SenderBankCode,
		nameEnc, nameHash, ver.SenderAccount, ver.ReceiverBank, ver.ReceiverAccount, ver.ReceiverName,
		nullable(bankAccountID), verifyStatus, matchStatus)
	return err
}

// scheduleMatch runs the matcher at event time + grace window, or right away when the
// resident already typed a house number before (or right after) sending the slip.
func (p *Processor) scheduleMatch(ctx context.Context, v *tenant.Village, slipID string, in tasks.Image) error {
	at := in.Time().Add(v.Grace)
	if in.UserID != "" {
		texts, err := p.Contexts.Between(ctx, v.ID, in.GroupID, in.UserID, in.Time().Add(-p.Cfg.MatchTextLookback), p.now())
		if err != nil {
			return err
		}
		if len(texts) > 0 {
			at = p.now()
		}
	}
	return p.Queue.Enqueue(ctx, tasks.TypeMatch, "match:"+slipID, tasks.Match{
		SlipID: slipID, VillageID: v.ID, ChannelRowID: in.ChannelRowID,
		ReplyToken: in.ReplyToken, QuoteToken: in.QuoteToken, EventTimeMs: in.EventTimeMs,
	}, asynq.ProcessAt(at))
}

func extension(ctype string) string {
	switch {
	case strings.Contains(ctype, "png"):
		return ".png"
	case strings.Contains(ctype, "webp"):
		return ".webp"
	case strings.Contains(ctype, "gif"):
		return ".gif"
	default:
		return ".jpg"
	}
}

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
