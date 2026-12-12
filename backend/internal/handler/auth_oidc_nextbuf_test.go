package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/ent/authidentity"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestOIDCResolveEmail(t *testing.T) {
	id := &oidcIDTokenClaims{Email: "member@example.com", EmailVerified: boolPtr(true)}
	for _, tc := range []struct {
		name     string
		body     string
		path     string
		email    string
		verified *bool
	}{
		{"token only", `{}`, "", id.Email, boolPtr(true)},
		{"same address", `{"email":"Member@example.com"}`, "", "Member@example.com", boolPtr(true)},
		{"different address", `{"email":"other@example.com"}`, "", "other@example.com", nil},
		{"explicit false", `{"email":"member@example.com","email_verified":false}`, "", id.Email, boolPtr(false)},
		{"nested", `{"data":{"email":"other@example.com","email_verified":true}}`, "", "other@example.com", boolPtr(true)},
		{"different objects", `{"email_verified":true,"user":{"email":"other@example.com"}}`, "", "other@example.com", nil},
		{"custom path", `{"account":{"mail":"other@example.com","email_verified":true}}`, "account.mail", "other@example.com", boolPtr(true)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := oidcParseUserInfo(tc.body, config.OIDCConnectConfig{UserInfoEmailPath: tc.path})
			email, verified := oidcResolveEmail(info, id)
			require.Equal(t, tc.email, email)
			require.Equal(t, tc.verified, verified)
		})
	}
}

func nextBufCallback(t *testing.T, handler *AuthHandler) string {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/oidc/callback?code=code&state=state", nil)
	req.AddCookie(encodedCookie(oidcOAuthStateCookieName, "state"))
	req.AddCookie(encodedCookie(oidcOAuthVerifierCookie, "verifier"))
	req.AddCookie(encodedCookie(oidcOAuthNonceCookie, "nonce-member"))
	req.AddCookie(encodedCookie(oidcOAuthIntentCookieName, oauthIntentLogin))
	req.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser"))
	c.Request = req
	handler.OIDCOAuthCallback(c)
	require.Equal(t, http.StatusFound, recorder.Code)
	return recorder.Header().Get("Location")
}

func TestOIDCNextBufSignupWithPublicRegistrationDisabled(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name                string
		verified            bool
		missing             bool
		requireVerification bool
	}{
		{name: "verified email", verified: true, requireVerification: true},
		{name: "unconfirmed email", requireVerification: true},
		{name: "missing verification claim", missing: true, requireVerification: true},
		{name: "unconfirmed email with optional verification"},
		{name: "missing claim with optional verification", missing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, cleanup := newOIDCTestProvider(t, oidcProviderFixture{
				Issuer: service.NextBufIssuer, Subject: "member", PreferredUsername: "member",
				Email: "member@example.com", EmailVerified: tc.verified, OmitVerification: tc.missing,
			})
			t.Cleanup(cleanup)
			handler, client := newOIDCOAuthHandlerAndClientWithSettings(t, false, cfg, map[string]string{
				service.SettingKeyRegistrationEnabled:             "false",
				service.SettingKeyOIDCConnectRequireEmailVerified: boolSettingValue(tc.requireVerification),
			})
			t.Cleanup(func() { _ = client.Close() })
			_, _, err := handler.authService.Register(ctx, "local@example.com", "local-test")
			require.ErrorIs(t, err, service.ErrRegDisabled)

			location := nextBufCallback(t, handler)
			if !tc.verified {
				require.NotContains(t, location, "access_token=")
				require.NotContains(t, location, "refresh_token=")
				require.Zero(t, client.User.Query().CountX(ctx))
				require.Zero(t, client.AuthIdentity.Query().CountX(ctx))
				if tc.requireVerification {
					require.Contains(t, location, "email_not_verified")
					require.Zero(t, client.PendingAuthSession.Query().CountX(ctx))
				} else {
					require.Equal(t, "/auth/oidc/callback", location)
					require.Equal(t, 1, client.PendingAuthSession.Query().CountX(ctx))
				}
				return
			}
			require.Contains(t, location, "access_token=")
			require.Contains(t, location, "refresh_token=")
			require.Zero(t, client.PendingAuthSession.Query().CountX(ctx))
			user := client.User.Query().OnlyX(ctx)
			require.Equal(t, "oidc", user.SignupSource)
			require.Equal(t, "member@example.com", user.Email)
			require.True(t, client.AuthIdentity.Query().Where(authidentity.ProviderTypeEQ("email")).ExistX(ctx))
			identity := client.AuthIdentity.Query().Where(authidentity.ProviderTypeEQ("oidc")).OnlyX(ctx)
			require.Equal(t, user.ID, identity.UserID)
			require.Equal(t, service.NextBufIssuer, identity.ProviderKey)
			require.Equal(t, "member", identity.ProviderSubject)
			require.Equal(t, "member@example.com", identity.Metadata["compat_email"])
			require.Equal(t, tc.verified, identity.Metadata["email_verified"])
			require.Equal(t, !tc.missing, identity.Metadata["email_verified_present"])

			// Repeat logins use the existing identity's normal login checks, including MFA.
			require.Equal(t, "/auth/oidc/callback", nextBufCallback(t, handler))
			session := client.PendingAuthSession.Query().OnlyX(ctx)
			require.Equal(t, &user.ID, session.TargetUserID)
			require.Equal(t, 1, client.User.Query().CountX(ctx))
		})
	}
}

func TestOIDCNextBufSignupGuards(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name    string
		setting string
		value   string
	}{
		{"unsigned", service.SettingKeyOIDCConnectValidateIDToken, "false"},
		{"invitation", service.SettingKeyInvitationCodeEnabled, "true"},
		{"force local email", service.SettingKeyForceEmailOnThirdPartySignup, "true"},
		{"backend only", service.SettingKeyBackendModeEnabled, "true"},
		{"email blocked", service.SettingKeyRegistrationEmailBlacklist, `["member@example.com"]`},
		{"domain restricted", service.SettingKeyRegistrationEmailSuffixWhitelist, `["@another.example"]`},
		{"other issuer", "", ""},
		{"email in use", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issuer := service.NextBufIssuer
			if tc.name == "other issuer" {
				issuer = "https://www.nextbuf.com.example.org"
			}
			cfg, cleanup := newOIDCTestProvider(t, oidcProviderFixture{
				Issuer: issuer, Subject: "member", Email: "member@example.com", EmailVerified: true,
			})
			t.Cleanup(cleanup)
			settings := map[string]string{service.SettingKeyRegistrationEnabled: "false"}
			if tc.setting != "" {
				settings[tc.setting] = tc.value
			}
			handler, client := newOIDCOAuthHandlerAndClientWithSettings(t, false, cfg, settings)
			t.Cleanup(func() { _ = client.Close() })
			if tc.name == "email in use" {
				client.User.Create().SetEmail("member@example.com").SetPasswordHash("hash").SaveX(ctx)
			}
			before := client.User.Query().CountX(ctx)
			location := nextBufCallback(t, handler)
			require.NotContains(t, location, "access_token=")
			require.Equal(t, before, client.User.Query().CountX(ctx))
			require.Zero(t, client.AuthIdentity.Query().CountX(ctx))
		})
	}
}

func TestRegisterNextBufOIDCRejectsUnverifiedEmail(t *testing.T) {
	ctx := context.Background()
	handler, client := newOAuthPendingFlowTestHandler(t, false)
	t.Cleanup(func() { _ = client.Close() })
	pair, err := handler.authService.RegisterNextBufOIDC(ctx, service.EmailOAuthIdentityInput{
		ProviderType: "oidc", ProviderKey: service.NextBufIssuer, ProviderSubject: "member",
		Email: "member@example.com", EmailVerified: false,
		UpstreamMetadata: map[string]any{"synthetic_email": "oidc-member@oidc-connect.invalid"},
	}, "")
	require.ErrorContains(t, err, "OAUTH_EMAIL_NOT_VERIFIED")
	require.Nil(t, pair)
	require.Zero(t, client.User.Query().CountX(ctx))
	require.Zero(t, client.AuthIdentity.Query().CountX(ctx))
}

func TestOIDCNextBufSignupRollsBackOnIdentityConflict(t *testing.T) {
	ctx := context.Background()
	handler, client := newOAuthPendingFlowTestHandler(t, false)
	t.Cleanup(func() { _ = client.Close() })
	owner := client.User.Create().SetEmail("existing@example.com").SetPasswordHash("hash").SaveX(ctx)
	client.AuthIdentity.Create().SetProviderType("oidc").SetProviderKey(service.NextBufIssuer).
		SetProviderSubject("member").SetUserID(owner.ID).SaveX(ctx)

	// Another callback claimed this subject after the handler's initial lookup.
	pair, err := handler.authService.RegisterNextBufOIDC(ctx, service.EmailOAuthIdentityInput{
		ProviderType: "oidc", ProviderKey: service.NextBufIssuer, ProviderSubject: "member",
		Email: "new@example.com", EmailVerified: true,
	}, "")
	require.Error(t, err)
	require.Nil(t, pair)
	require.Equal(t, owner.ID, client.User.Query().OnlyX(ctx).ID)
	require.Equal(t, owner.ID, client.AuthIdentity.Query().OnlyX(ctx).UserID)
}
