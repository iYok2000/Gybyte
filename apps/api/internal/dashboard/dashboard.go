// Package dashboard serves the admin API used by apps/web: monthly status per house,
// the Yellow Queue (slips waiting for a house or a decision), and Excel export.
// Every /villages/:villageId route checks the caller's access to that village first.
package dashboard

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iYok2000/gybyte/apps/api/internal/auth"
	"github.com/iYok2000/gybyte/apps/api/internal/config"
	"github.com/iYok2000/gybyte/apps/api/internal/quota"
	"github.com/iYok2000/gybyte/apps/api/internal/reconcile"
	"github.com/iYok2000/gybyte/apps/api/internal/secure"
	"github.com/iYok2000/gybyte/apps/api/internal/storage"
	"github.com/iYok2000/gybyte/apps/api/internal/tenant"
)

const (
	ctxVillage = "dashboard.village"
	ctxRole    = "dashboard.role"
)

type Handler struct {
	db        *pgxpool.Pool
	cfg       *config.Config
	tenants   *tenant.Repo
	quota     *quota.Guard
	store     storage.Store
	cipher    *secure.Cipher
	reconcile *reconcile.Service
	log       *slog.Logger
}

func NewHandler(db *pgxpool.Pool, cfg *config.Config, tenants *tenant.Repo, q *quota.Guard, store storage.Store,
	c *secure.Cipher, r *reconcile.Service, log *slog.Logger) *Handler {
	return &Handler{db: db, cfg: cfg, tenants: tenants, quota: q, store: store, cipher: c, reconcile: r, log: log}
}

func (h *Handler) Routes(g *gin.RouterGroup) {
	g.GET("/villages", h.listVillages)

	v := g.Group("/villages/:villageId", h.villageAccess(auth.RoleViewer))
	v.GET("/summary", h.summary)
	v.GET("/houses", h.houses)
	v.GET("/review-queue", h.reviewQueue)
	v.GET("/reports/income.xlsx", h.exportIncome)

	m := g.Group("/villages/:villageId", h.villageAccess(auth.RoleManager))
	m.POST("/dues/generate", h.generateDues)
	m.POST("/slips/:slipId/resolve", h.resolveSlip)
	m.POST("/slips/:slipId/reject", h.rejectSlip)
}

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func (h *Handler) villageAccess(min string) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.Param("villageId")
		if !uuidRe.MatchString(id) {
			c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"error": "not_found"})
			return
		}
		u := auth.CurrentUser(c)
		role, err := auth.VillageRole(c.Request.Context(), h.db, u, id)
		if err != nil {
			h.internal(c, err)
			return
		}
		if role == "" {
			c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"error": "not_found"}) // do not reveal other tenants
			return
		}
		if min == auth.RoleManager && role != auth.RoleManager {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "forbidden"})
			return
		}
		v, err := h.tenants.Village(c.Request.Context(), id)
		if err != nil {
			h.internal(c, err)
			return
		}
		c.Set(ctxVillage, v)
		c.Set(ctxRole, role)
		c.Next()
	}
}

func village(c *gin.Context) *tenant.Village {
	v, _ := c.Get(ctxVillage)
	return v.(*tenant.Village)
}

func (h *Handler) internal(c *gin.Context, err error) {
	h.log.Error("dashboard", "err", err, "path", c.FullPath())
	c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "internal"})
}

// parsePeriod reads ?period=YYYY-MM (default: current month in the village time zone).
func parsePeriod(c *gin.Context, v *tenant.Village) (time.Time, error) {
	p := c.Query("period")
	if p == "" {
		return tenant.MonthStart(time.Now(), v.Location), nil
	}
	t, err := time.Parse("2006-01", p)
	if err != nil {
		return time.Time{}, errors.New("period must be YYYY-MM")
	}
	return t, nil
}

func (h *Handler) listVillages(c *gin.Context) {
	u := auth.CurrentUser(c)
	rows, err := h.db.Query(c.Request.Context(), `
		SELECT v.id, v.name, v.code,
		       CASE WHEN $2 IN ('owner', 'admin') THEN 'manager' ELSE m.role END
		FROM villages v
		LEFT JOIN village_members m ON m.village_id = v.id AND m.user_id = $3
		WHERE v.organization_id = $1 AND ($2 IN ('owner', 'admin') OR m.user_id IS NOT NULL)
		ORDER BY v.name`, u.OrganizationID, u.OrgRole, u.ID)
	if err != nil {
		h.internal(c, err)
		return
	}
	defer rows.Close()
	type item struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Code string `json:"code"`
		Role string `json:"role"`
	}
	out := []item{}
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.ID, &it.Name, &it.Code, &it.Role); err != nil {
			h.internal(c, err)
			return
		}
		out = append(out, it)
	}
	c.JSON(http.StatusOK, gin.H{"villages": out})
}

func (h *Handler) houses(c *gin.Context) {
	rows, err := h.db.Query(c.Request.Context(), `SELECT id, house_no FROM houses
		WHERE village_id = $1 AND status = 'active' ORDER BY length(house_no_key), house_no_key`, village(c).ID)
	if err != nil {
		h.internal(c, err)
		return
	}
	defer rows.Close()
	type item struct {
		ID      string `json:"id"`
		HouseNo string `json:"house_no"`
	}
	out := []item{}
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.ID, &it.HouseNo); err != nil {
			h.internal(c, err)
			return
		}
		out = append(out, it)
	}
	c.JSON(http.StatusOK, gin.H{"houses": out})
}

func baht(satang int64) string { return fmt.Sprintf("%d.%02d", satang/100, satang%100) }
