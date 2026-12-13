// Package auth implements email + password login with server-side sessions.
//
// The browser holds an opaque random token in an HttpOnly cookie (SameSite=Lax, Secure in
// production). PostgreSQL stores only SHA-256(token). State-changing requests must also
// carry an Origin header from ALLOWED_ORIGINS (CSRF defence on top of SameSite).
package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"

	"github.com/iYok2000/gybyte/apps/api/internal/audit"
	"github.com/iYok2000/gybyte/apps/api/internal/config"
	"github.com/iYok2000/gybyte/apps/api/internal/dbx"
	"github.com/iYok2000/gybyte/apps/api/internal/secure"
)

const ctxUser = "auth.user"

type User struct {
	ID             string `json:"id"`
	OrganizationID string `json:"organization_id"`
	Email          string `json:"email"`
	DisplayName    string `json:"display_name"`
	OrgRole        string `json:"org_role"`
	sessionID      string
}

type Service struct {
	db  *pgxpool.Pool
	rdb *redis.Client
	cfg *config.Config
	// bcrypt hash of a random string, compared when the email is unknown so the response
	// time does not reveal which emails exist.
	dummyHash []byte
}

func NewService(db *pgxpool.Pool, rdb *redis.Client, cfg *config.Config) *Service {
	h, _ := bcrypt.GenerateFromPassword([]byte("dummy-password-for-timing"), bcrypt.DefaultCost)
	return &Service{db: db, rdb: rdb, cfg: cfg, dummyHash: h}
}

func HashPassword(pw string) (string, error) {
	if len(pw) < 10 {
		return "", errors.New("password must be at least 10 characters")
	}
	h, err := bcrypt.GenerateFromPassword([]byte(pw), 12)
	return string(h), err
}

// Routes registers /auth endpoints on g.
func (s *Service) Routes(g *gin.RouterGroup) {
	g.POST("/auth/login", s.login)
	g.POST("/auth/logout", s.logout)
	g.GET("/auth/me", s.Require(), s.me)
}

type loginRequest struct {
	Email    string `json:"email" binding:"required,email,max=254"`
	Password string `json:"password" binding:"required,max=200"`
}

func (s *Service) login(c *gin.Context) {
	var req loginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_request"})
		return
	}
	ctx := c.Request.Context()
	email := strings.ToLower(strings.TrimSpace(req.Email))

	// 10 attempts per IP+email per 15 minutes.
	limitKey := fmt.Sprintf("login:%s:%s", c.ClientIP(), email)
	n, err := s.rdb.Incr(ctx, limitKey).Result()
	if err == nil && n == 1 {
		s.rdb.Expire(ctx, limitKey, 15*time.Minute)
	}
	if n > 10 {
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "too_many_attempts"})
		return
	}

	var (
		u      User
		hash   string
		status string
	)
	err = s.db.QueryRow(ctx, `SELECT id, organization_id, email, display_name, org_role, password_hash, status
		FROM users WHERE email = $1`, email).Scan(&u.ID, &u.OrganizationID, &u.Email, &u.DisplayName, &u.OrgRole, &hash, &status)
	if dbx.IsNoRows(err) {
		_ = bcrypt.CompareHashAndPassword(s.dummyHash, []byte(req.Password))
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid_credentials"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal"})
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(req.Password)) != nil || status != "active" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid_credentials"})
		return
	}
	s.rdb.Del(ctx, limitKey)

	token, err := secure.RandomToken(32)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal"})
		return
	}
	expires := time.Now().Add(s.cfg.SessionTTL)
	if _, err := s.db.Exec(ctx, `INSERT INTO user_sessions (user_id, token_hash, expires_at, ip, user_agent)
		VALUES ($1, $2, $3, NULLIF($4, '')::inet, $5)`,
		u.ID, secure.SHA256([]byte(token)), expires, c.ClientIP(), truncate(c.Request.UserAgent(), 300)); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal"})
		return
	}
	_, _ = s.db.Exec(ctx, `UPDATE users SET last_login_at = now() WHERE id = $1`, u.ID)
	_ = audit.Log(ctx, s.db, audit.Entry{OrganizationID: u.OrganizationID, ActorUserID: &u.ID,
		Action: "auth.login", EntityType: "user", EntityID: u.ID, IP: c.ClientIP()})

	s.setCookie(c, token, int(s.cfg.SessionTTL.Seconds()))
	c.JSON(http.StatusOK, gin.H{"user": u})
}

func (s *Service) logout(c *gin.Context) {
	if token, err := c.Cookie(s.cfg.SessionCookieName); err == nil && token != "" {
		_, _ = s.db.Exec(c.Request.Context(), `DELETE FROM user_sessions WHERE token_hash = $1`, secure.SHA256([]byte(token)))
	}
	s.setCookie(c, "", -1)
	c.Status(http.StatusNoContent)
}

func (s *Service) me(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"user": CurrentUser(c)})
}

func (s *Service) setCookie(c *gin.Context, value string, maxAge int) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     s.cfg.SessionCookieName,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   s.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

// Require rejects requests without a valid session and stores the user in the context.
func (s *Service) Require() gin.HandlerFunc {
	return func(c *gin.Context) {
		token, err := c.Cookie(s.cfg.SessionCookieName)
		if err != nil || token == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthenticated"})
			return
		}
		u, err := s.lookup(c.Request.Context(), token)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthenticated"})
			return
		}
		c.Set(ctxUser, u)
		c.Next()
	}
}

func (s *Service) lookup(ctx context.Context, token string) (*User, error) {
	var u User
	var lastSeen time.Time
	err := s.db.QueryRow(ctx, `
		SELECT u.id, u.organization_id, u.email, u.display_name, u.org_role, s.id, s.last_seen_at
		FROM user_sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = $1 AND s.expires_at > now() AND u.status = 'active'`,
		secure.SHA256([]byte(token))).Scan(&u.ID, &u.OrganizationID, &u.Email, &u.DisplayName, &u.OrgRole, &u.sessionID, &lastSeen)
	if err != nil {
		return nil, err
	}
	if time.Since(lastSeen) > 5*time.Minute {
		_, _ = s.db.Exec(ctx, `UPDATE user_sessions SET last_seen_at = now() WHERE id = $1`, u.sessionID)
	}
	return &u, nil
}

func CurrentUser(c *gin.Context) *User {
	if v, ok := c.Get(ctxUser); ok {
		if u, ok := v.(*User); ok {
			return u
		}
	}
	return nil
}

// OriginGuard rejects state-changing browser requests whose Origin is not allowed.
func OriginGuard(allowed []string) gin.HandlerFunc {
	set := map[string]bool{}
	for _, o := range allowed {
		set[o] = true
	}
	return func(c *gin.Context) {
		switch c.Request.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			c.Next()
			return
		}
		if !set[strings.TrimRight(c.GetHeader("Origin"), "/")] {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "bad_origin"})
			return
		}
		c.Next()
	}
}

// Village roles: "manager" can change data, "viewer" can read.
const (
	RoleManager = "manager"
	RoleViewer  = "viewer"
)

// VillageRole returns the user's role for a village, or "" when the user has no access.
// owner/admin of the village's organization are managers of every village in it.
func VillageRole(ctx context.Context, q dbx.Querier, u *User, villageID string) (string, error) {
	var role string
	err := q.QueryRow(ctx, `
		SELECT CASE WHEN $2 IN ('owner', 'admin') THEN 'manager' ELSE m.role END
		FROM villages v
		LEFT JOIN village_members m ON m.village_id = v.id AND m.user_id = $3
		WHERE v.id = $1 AND v.organization_id = $4
		  AND ($2 IN ('owner', 'admin') OR m.user_id IS NOT NULL)`,
		villageID, u.OrgRole, u.ID, u.OrganizationID).Scan(&role)
	if dbx.IsNoRows(err) {
		return "", nil
	}
	return role, err
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
