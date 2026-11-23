package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"auth_service/internal/domain"
	"auth_service/internal/domain/dto"
	"auth_service/internal/usecases"
	"github.com/gin-gonic/gin"
)

type usernameCheckAuthUsecase struct {
	usecases.AuthUsecaseInterface
	available bool
	username  string
	err       error
}

func (f *usernameCheckAuthUsecase) CheckUsername(_ context.Context, username string) (bool, error) {
	f.username = username
	return f.available, f.err
}

func TestCheckUsernameRouteReturnsAvailability(t *testing.T) {
	gin.SetMode(gin.TestMode)
	checker := &usernameCheckAuthUsecase{available: true}
	controller := NewAuthController(checker, nil, nil, healthTestLogger{}, false, "")
	router := gin.New()
	controller.Route(router.Group("/api/v1"))

	request := httptest.NewRequest(http.MethodGet, "/api/v1/auth/check-username?username=available-name", nil)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body = %s", response.Code, http.StatusOK, response.Body.String())
	}
	var body struct {
		Success bool                             `json:"success"`
		Data    dto.UsernameAvailabilityResponse `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !body.Success || !body.Data.Available || body.Data.Username != "available-name" || checker.username != "available-name" {
		t.Fatalf("unexpected username availability response: %+v", body)
	}
}

func TestCheckUsernameRouteRejectsInvalidUsername(t *testing.T) {
	gin.SetMode(gin.TestMode)
	checker := &usernameCheckAuthUsecase{err: domain.ErrInvalidUsername}
	controller := NewAuthController(checker, nil, nil, healthTestLogger{}, false, "")
	router := gin.New()
	controller.Route(router.Group("/api/v1"))

	request := httptest.NewRequest(http.MethodGet, "/api/v1/auth/check-username?username=%20%20", nil)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)

	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "username") {
		t.Fatalf("status = %d, want %d; body = %s", response.Code, http.StatusBadRequest, response.Body.String())
	}
}

func TestBuildGoogleFrontendCallbackURL(t *testing.T) {
	callbackURL, err := buildGoogleFrontendCallbackURL(
		"http://localhost:5173/oauth/callback",
		url.Values{
			"access_token":  {"token+/="},
			"refresh_token": {"refresh-token"},
		},
	)
	if err != nil {
		t.Fatalf("buildGoogleFrontendCallbackURL() error = %v", err)
	}

	parsed, err := url.Parse(callbackURL)
	if err != nil {
		t.Fatalf("returned callback URL is invalid: %v", err)
	}
	if parsed.Scheme != "http" || parsed.Host != "localhost:5173" || parsed.Path != "/oauth/callback" {
		t.Fatalf("callback URL target = %q", callbackURL)
	}
	values, err := url.ParseQuery(parsed.Fragment)
	if err != nil {
		t.Fatalf("callback URL fragment is invalid: %v", err)
	}
	if values.Get("access_token") != "token+/=" || values.Get("refresh_token") != "refresh-token" {
		t.Fatalf("callback URL fragment did not preserve token values: %q", parsed.Fragment)
	}
}

func TestBuildGoogleFrontendCallbackURLRejectsUnsafeTarget(t *testing.T) {
	for _, target := range []string{
		"javascript:alert(1)",
		"https://user:password@example.com/callback",
		"https://example.com/callback?next=/",
		"https://example.com/callback#existing",
		"http://example.com/callback",
	} {
		t.Run(target, func(t *testing.T) {
			if _, err := buildGoogleFrontendCallbackURL(target, url.Values{}); err == nil {
				t.Fatal("buildGoogleFrontendCallbackURL() error = nil, want invalid callback URL error")
			}
		})
	}
}
