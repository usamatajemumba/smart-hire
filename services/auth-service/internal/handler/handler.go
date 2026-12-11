// Package handler exposes auth-service over HTTP using Gin.
package handler

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/usamatajemumba/smart-hire/pkg/apperr"
	"github.com/usamatajemumba/smart-hire/pkg/auth"
	"github.com/usamatajemumba/smart-hire/pkg/httpx"
	"github.com/usamatajemumba/smart-hire/services/auth-service/internal/service"
	"github.com/usamatajemumba/smart-hire/services/auth-service/internal/token"
)

type Handler struct {
	svc      *service.Service
	issuer   *token.Issuer
	verifier *auth.Verifier
}

func New(svc *service.Service, issuer *token.Issuer, verifier *auth.Verifier) *Handler {
	return &Handler{svc: svc, issuer: issuer, verifier: verifier}
}

// Register mounts the routes:
//
//	GET  /.well-known/jwks.json     public keys (gateway + services fetch this)
//	POST /oauth/token               client-credentials grant (internal, not routed by the gateway)
//	POST /api/v1/auth/register|login|refresh|logout   (public via the gateway)
//	GET  /api/v1/auth/me            needs a user access token
func (h *Handler) Register(r *gin.Engine) {
	r.GET("/.well-known/jwks.json", h.jwks)
	r.POST("/oauth/token", h.serviceToken)

	a := r.Group("/api/v1/auth")
	a.POST("/register", h.register)
	a.POST("/login", h.login)
	a.POST("/refresh", h.refresh)
	a.POST("/logout", h.logout)
	a.GET("/me", auth.RequireUser(h.verifier), h.me)
}

// ---------- request DTOs ----------

type registerReq struct {
	Email    string `json:"email" binding:"required,email,max=254"`
	Password string `json:"password" binding:"required,min=8,max=72"`
	FullName string `json:"full_name" binding:"required,min=2,max=150"`
	Role     string `json:"role" binding:"required,oneof=recruiter candidate"`
}

type loginReq struct {
	Email    string `json:"email" binding:"required,max=254"`
	Password string `json:"password" binding:"required,max=72"`
}

type refreshReq struct {
	RefreshToken string `json:"refresh_token" binding:"required,max=100"`
}

// ---------- handlers ----------

func (h *Handler) jwks(c *gin.Context) {
	// Short cache: lets clients avoid refetching on every token, while a newly
	// published key (rotation) is picked up within minutes.
	c.Header("Cache-Control", "public, max-age=300")
	c.JSON(http.StatusOK, h.issuer.JWKS())
}

func (h *Handler) register(c *gin.Context) {
	var req registerReq
	if err := httpx.BindJSON(c, &req); err != nil {
		httpx.Error(c, err)
		return
	}
	u, err := h.svc.Register(c.Request.Context(), service.RegisterInput{
		Email: req.Email, Password: req.Password, FullName: req.FullName, Role: auth.Role(req.Role),
	})
	if err != nil {
		httpx.Error(c, err)
		return
	}
	c.JSON(http.StatusCreated, u)
}

func (h *Handler) login(c *gin.Context) {
	var req loginReq
	if err := httpx.BindJSON(c, &req); err != nil {
		httpx.Error(c, err)
		return
	}
	pair, err := h.svc.Login(c.Request.Context(), req.Email, req.Password, meta(c))
	if err != nil {
		httpx.Error(c, err)
		return
	}
	noStore(c)
	c.JSON(http.StatusOK, pair)
}

func (h *Handler) refresh(c *gin.Context) {
	var req refreshReq
	if err := httpx.BindJSON(c, &req); err != nil {
		httpx.Error(c, err)
		return
	}
	pair, err := h.svc.Refresh(c.Request.Context(), req.RefreshToken, meta(c))
	if err != nil {
		httpx.Error(c, err)
		return
	}
	noStore(c)
	c.JSON(http.StatusOK, pair)
}

func (h *Handler) logout(c *gin.Context) {
	var req refreshReq
	if err := httpx.BindJSON(c, &req); err != nil {
		httpx.Error(c, err)
		return
	}
	if err := h.svc.Logout(c.Request.Context(), req.RefreshToken); err != nil {
		httpx.Error(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *Handler) me(c *gin.Context) {
	claims, _ := auth.ClaimsFromGin(c)
	id, err := uuid.Parse(claims.Subject)
	if err != nil {
		httpx.Error(c, apperr.Unauth("invalid token subject"))
		return
	}
	u, err := h.svc.Me(c.Request.Context(), id)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	c.JSON(http.StatusOK, u)
}

// serviceToken implements POST /oauth/token (RFC 6749 §4.4, client credentials).
// Body is application/x-www-form-urlencoded:
//
//	grant_type=client_credentials&audience=job-service&scope=jobs:read
//
// Client id/secret come from HTTP Basic auth (preferred) or the form fields
// client_id / client_secret.
func (h *Handler) serviceToken(c *gin.Context) {
	if gt := c.PostForm("grant_type"); gt != "client_credentials" {
		httpx.Error(c, apperr.Validation("grant_type must be client_credentials"))
		return
	}
	id, secret, ok := c.Request.BasicAuth()
	if !ok {
		id, secret = c.PostForm("client_id"), c.PostForm("client_secret")
	}
	tok, err := h.svc.IssueServiceToken(c.Request.Context(), id, secret,
		c.PostForm("audience"), strings.Fields(c.PostForm("scope")))
	if err != nil {
		httpx.Error(c, err)
		return
	}
	noStore(c)
	c.JSON(http.StatusOK, tok)
}

// noStore: token responses must never be cached by browsers or proxies (RFC 6749 §5.1).
func noStore(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Pragma", "no-cache")
}

func meta(c *gin.Context) service.ClientMeta {
	return service.ClientMeta{UserAgent: c.GetHeader("User-Agent"), IP: c.ClientIP()}
}
