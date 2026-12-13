// Package line contains the LINE Messaging API pieces: webhook payload types, signature
// verification, and an HTTP client for stateless tokens, message content and replies.
package line

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"time"
)

// VerifySignature checks x-line-signature: base64(HMAC-SHA256(channelSecret, rawBody)).
// It must run on the raw request body, before any JSON decoding.
func VerifySignature(channelSecret string, rawBody []byte, signature string) bool {
	if signature == "" {
		return false
	}
	got, err := base64.StdEncoding.DecodeString(signature)
	if err != nil {
		return false
	}
	m := hmac.New(sha256.New, []byte(channelSecret))
	m.Write(rawBody)
	return hmac.Equal(got, m.Sum(nil))
}

// Sign is the inverse of VerifySignature (used by the dev webhook simulator).
func Sign(channelSecret string, rawBody []byte) string {
	m := hmac.New(sha256.New, []byte(channelSecret))
	m.Write(rawBody)
	return base64.StdEncoding.EncodeToString(m.Sum(nil))
}

// Envelope is the top-level webhook body. Only destination is read before the signature
// is verified, because the channel secret is chosen by destination.
type Envelope struct {
	Destination string  `json:"destination"`
	Events      []Event `json:"events"`
}

type Event struct {
	Type            string          `json:"type"`
	Mode            string          `json:"mode"`
	Timestamp       int64           `json:"timestamp"`
	WebhookEventID  string          `json:"webhookEventId"`
	DeliveryContext DeliveryContext `json:"deliveryContext"`
	ReplyToken      string          `json:"replyToken"`
	Source          Source          `json:"source"`
	Message         *Message        `json:"message,omitempty"`
	Joined          json.RawMessage `json:"joined,omitempty"`
}

type DeliveryContext struct {
	IsRedelivery bool `json:"isRedelivery"`
}

type Source struct {
	Type    string `json:"type"` // user | group | room
	UserID  string `json:"userId"`
	GroupID string `json:"groupId"`
	RoomID  string `json:"roomId"`
}

type Message struct {
	ID              string           `json:"id"`
	Type            string           `json:"type"` // text | image | ...
	Text            string           `json:"text"`
	QuoteToken      string           `json:"quoteToken"`
	QuotedMessageID string           `json:"quotedMessageId"`
	ContentProvider *ContentProvider `json:"contentProvider,omitempty"`
}

type ContentProvider struct {
	Type string `json:"type"` // line | external
}

func (e Event) Time() time.Time { return time.UnixMilli(e.Timestamp) }

// Event types handled by MVP v1.
const (
	EventMessage       = "message"
	EventMessageEdited = "messageEdited"
	EventJoin          = "join"
	EventLeave         = "leave"

	MessageText  = "text"
	MessageImage = "image"

	SourceGroup = "group"
)
