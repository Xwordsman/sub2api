package service

import (
	"context"
	"net/mail"
	"strings"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const NextBufIssuer = "https://www.nextbuf.com"

// RegisterNextBufOIDC is only called for a validated NextBuf ID token and a new
// subject. Never log in an existing account by email, even on a concurrent signup.
func (s *AuthService) RegisterNextBufOIDC(ctx context.Context, input EmailOAuthIdentityInput, promoCode string) (*TokenPair, error) {
	if s == nil || s.userRepo == nil || s.entClient == nil || s.settingService == nil {
		return nil, ErrServiceUnavailable
	}
	if input.ProviderType != "oidc" || input.ProviderKey != NextBufIssuer || strings.TrimSpace(input.ProviderSubject) == "" {
		return nil, ErrRegDisabled
	}
	if s.settingService.IsInvitationCodeEnabled(ctx) {
		return nil, ErrOAuthInvitationRequired
	}
	email := strings.ToLower(strings.TrimSpace(input.Email))
	address, err := mail.ParseAddress(email)
	if err != nil || address.Address != email || len(email) > 255 || isReservedEmail(email) {
		return nil, infraerrors.BadRequest("INVALID_EMAIL", "invalid email")
	}
	if err := s.validateRegistrationEmailSuffixPolicy(ctx, email); err != nil {
		return nil, err
	}
	if s.settingService.IsRegistrationEmailBlacklisted(ctx, email) {
		return nil, ErrEmailBlocked
	}

	// An unconfirmed address is profile data only. The reserved local address
	// cannot be used for email sign-in or password recovery.
	localEmail := email
	if !input.EmailVerified {
		exists, err := s.existsByEmailOrAlias(ctx, email)
		if err != nil {
			return nil, ErrServiceUnavailable
		}
		if exists {
			return nil, ErrEmailExists
		}
		localEmail, _ = input.UpstreamMetadata["synthetic_email"].(string)
		if !strings.HasSuffix(localEmail, OIDCConnectSyntheticEmailDomain) {
			return nil, ErrEmailReserved
		}
	}
	plan := s.resolveSignupGrantPlan(ctx, "oidc")
	user, err := s.newEmailOAuthUser(ctx, localEmail, input.Username, "oidc", plan)
	if err != nil {
		return nil, err
	}
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return nil, ErrServiceUnavailable
	}
	defer func() { _ = tx.Rollback() }()
	txCtx := dbent.NewTxContext(ctx, tx)
	if err := s.userRepo.CreateWithEmailAliasGuard(txCtx, user); err != nil {
		return nil, err
	}
	if err := s.ensureEmailOAuthIdentity(txCtx, user.ID, input); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, ErrServiceUnavailable
	}

	s.bootstrapEmailOAuthUser(ctx, user, plan, "")
	user = s.applyOAuthSignupPromoCode(ctx, user, promoCode)
	s.RecordSuccessfulLogin(ctx, user.ID)
	return s.GenerateTokenPair(ctx, user, "")
}
