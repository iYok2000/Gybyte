package slip

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Verifier verifies a slip QR payload with a slip verification provider.
type Verifier interface {
	VerifyPayload(ctx context.Context, payload, remark string) (*Verification, error)
}

// Verification is the provider-neutral result the pipeline works with.
type Verification struct {
	TransRef        string
	Amount          float64
	TransferredAt   time.Time
	ProviderDup     bool // EasySlip isDuplicate (checkDuplicate=true)
	SenderBankCode  string
	SenderName      string // PII
	SenderAccount   string // masked by the bank
	ReceiverBank    string
	ReceiverName    string
	ReceiverAccount string // masked by the bank
	// Account EasySlip matched among the platform's registered accounts (matchAccount=true).
	// nil = the receiver is not one of our registered village accounts.
	Matched *MatchedAccount
}

type MatchedAccount struct {
	BankCode   string
	BankNumber string
	NameTh     string
}

// ProviderError is a failed verification with a stable provider error code.
type ProviderError struct {
	HTTPStatus int
	Code       string // upper-case, e.g. SLIP_NOT_FOUND
	Message    string
}

func (e *ProviderError) Error() string {
	return fmt.Sprintf("easyslip: %d %s: %s", e.HTTPStatus, e.Code, e.Message)
}

const (
	CodeSlipNotFound = "SLIP_NOT_FOUND"
	CodeSlipPending  = "SLIP_PENDING" // Bangkok Bank slips younger than ~5 minutes
	CodeSlipExpired  = "SLIP_EXPIRED"
	CodeQuota        = "QUOTA_EXCEEDED"
	CodeRateLimit    = "RATE_LIMIT_EXCEEDED"
	CodeValidation   = "VALIDATION_ERROR"
	CodeInvalidQR    = "INVALID_PAYLOAD"
)

// Fake reports whether the slip does not exist at the bank (fake or edited slip).
func (e *ProviderError) Fake() bool {
	switch e.Code {
	case CodeSlipNotFound, CodeValidation, CodeInvalidQR, "QRCODE_NOT_FOUND":
		return true
	}
	return false
}

// Retryable reports transient failures worth retrying with backoff.
func (e *ProviderError) Retryable() bool {
	return e.Code == CodeRateLimit || e.HTTPStatus == http.StatusTooManyRequests || e.HTTPStatus >= 500
}

// EasySlip is a client for EasySlip API v2 (POST /v2/verify/bank with a QR payload).
type EasySlip struct {
	http    *http.Client
	baseURL string
	apiKey  string
}

func NewEasySlip(httpClient *http.Client, baseURL, apiKey string) *EasySlip {
	return &EasySlip{http: httpClient, baseURL: baseURL, apiKey: apiKey}
}

type esParty struct {
	Bank struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Short string `json:"short"`
	} `json:"bank"`
	Account struct {
		Name struct {
			Th string `json:"th"`
			En string `json:"en"`
		} `json:"name"`
		Bank *struct {
			Type    string `json:"type"`
			Account string `json:"account"`
		} `json:"bank"`
		Proxy *struct {
			Type    string `json:"type"`
			Account string `json:"account"`
		} `json:"proxy"`
	} `json:"account"`
}

func (p esParty) name() string {
	if p.Account.Name.Th != "" {
		return p.Account.Name.Th
	}
	return p.Account.Name.En
}

func (p esParty) account() string {
	if p.Account.Bank != nil && p.Account.Bank.Account != "" {
		return p.Account.Bank.Account
	}
	if p.Account.Proxy != nil {
		return p.Account.Proxy.Account
	}
	return ""
}

type esResponse struct {
	Success bool `json:"success"`
	Data    *struct {
		IsDuplicate    bool `json:"isDuplicate"`
		MatchedAccount *struct {
			Bank struct {
				Code      string `json:"code"`
				ShortCode string `json:"shortCode"`
			} `json:"bank"`
			NameTh     string `json:"nameTh"`
			BankNumber string `json:"bankNumber"`
		} `json:"matchedAccount"`
		AmountInSlip float64 `json:"amountInSlip"`
		RawSlip      struct {
			TransRef string `json:"transRef"`
			Date     string `json:"date"`
			Amount   struct {
				Amount float64 `json:"amount"`
			} `json:"amount"`
			Sender   esParty `json:"sender"`
			Receiver esParty `json:"receiver"`
		} `json:"rawSlip"`
	} `json:"data"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	// v1-style error body: {"status":400,"message":"duplicate_slip"}
	Message string `json:"message"`
}

func (c *EasySlip) VerifyPayload(ctx context.Context, payload, remark string) (*Verification, error) {
	body := map[string]any{
		"payload":        payload,
		"matchAccount":   true,
		"checkDuplicate": true,
	}
	if remark != "" {
		body["remark"] = remark
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v2/verify/bank", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}

	var out esResponse
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, &ProviderError{HTTPStatus: resp.StatusCode, Code: "BAD_RESPONSE", Message: truncate(string(b), 200)}
	}
	if resp.StatusCode != http.StatusOK || !out.Success || out.Data == nil {
		pe := &ProviderError{HTTPStatus: resp.StatusCode}
		if out.Error != nil {
			pe.Code, pe.Message = out.Error.Code, out.Error.Message
		} else {
			pe.Code = out.Message
		}
		pe.Code = strings.ToUpper(strings.TrimSpace(pe.Code))
		if pe.Code == "" {
			pe.Code = fmt.Sprintf("HTTP_%d", resp.StatusCode)
		}
		return nil, pe
	}

	d := out.Data
	v := &Verification{
		TransRef:        d.RawSlip.TransRef,
		Amount:          d.RawSlip.Amount.Amount,
		ProviderDup:     d.IsDuplicate,
		SenderBankCode:  d.RawSlip.Sender.Bank.ID,
		SenderName:      d.RawSlip.Sender.name(),
		SenderAccount:   d.RawSlip.Sender.account(),
		ReceiverBank:    d.RawSlip.Receiver.Bank.ID,
		ReceiverName:    d.RawSlip.Receiver.name(),
		ReceiverAccount: d.RawSlip.Receiver.account(),
	}
	if v.Amount == 0 {
		v.Amount = d.AmountInSlip
	}
	if t, err := time.Parse(time.RFC3339, d.RawSlip.Date); err == nil {
		v.TransferredAt = t
	}
	if m := d.MatchedAccount; m != nil {
		v.Matched = &MatchedAccount{BankCode: m.Bank.Code, BankNumber: digits(m.BankNumber), NameTh: m.NameTh}
	}
	if v.TransRef == "" {
		return nil, &ProviderError{HTTPStatus: resp.StatusCode, Code: "BAD_RESPONSE", Message: "missing transRef"}
	}
	return v, nil
}

func digits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
