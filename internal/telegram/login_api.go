package telegram

import (
	"context"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/tg"
)

// loginAPI adds the email requests to gotd's auth client, which makes them only
// inside auth.Session, a whole login of its own.
type loginAPI struct {
	*auth.Client

	api *tg.Client
}

// NewLoginAPI returns the LoginAPI of a real client. api must be the client's
// own, not one behind Login.Guard.
func NewLoginAPI(client *auth.Client, api *tg.Client) LoginAPI {
	return loginAPI{Client: client, api: api}
}

func (login loginAPI) SendEmailCode(
	ctx context.Context, phone, phoneCodeHash, email string,
) (*tg.AccountSentEmailCode, error) {
	sent, err := login.api.AccountSendVerifyEmailCode(ctx, &tg.AccountSendVerifyEmailCodeRequest{
		Purpose: &tg.EmailVerifyPurposeLoginSetup{PhoneNumber: phone, PhoneCodeHash: phoneCodeHash},
		Email:   email,
	})

	return sent, errors.Wrap(err, "sending a code to the login email")
}

func (login loginAPI) VerifyEmail(
	ctx context.Context, phone, phoneCodeHash, code string,
) (tg.AuthSentCodeClass, error) {
	verified, err := login.api.AccountVerifyEmail(ctx, &tg.AccountVerifyEmailRequest{
		Purpose:      &tg.EmailVerifyPurposeLoginSetup{PhoneNumber: phone, PhoneCodeHash: phoneCodeHash},
		Verification: &tg.EmailVerificationCode{Code: code},
	})
	if err != nil {
		return nil, errors.Wrap(err, "verifying the login email")
	}

	result, ok := verified.(*tg.AccountEmailVerifiedLogin)
	if !ok {
		//nolint:wrapcheck // a shape Telegram is not documented to return here; nothing to wrap.
		return nil, errors.Newf("verifying the login email: unexpected answer %T", verified)
	}

	return result.SentCode, nil
}

func (login loginAPI) SignInWithEmail(
	ctx context.Context, phone, phoneCodeHash, code string,
) (*tg.AuthAuthorization, error) {
	request := &tg.AuthSignInRequest{PhoneNumber: phone, PhoneCodeHash: phoneCodeHash}
	request.SetEmailVerification(&tg.EmailVerificationCode{Code: code})

	result, err := login.api.AuthSignIn(ctx, request)
	if err != nil {
		return nil, errors.Wrap(err, "signing in with the emailed code")
	}

	switch authorization := result.(type) {
	case *tg.AuthAuthorization:
		return authorization, nil
	case *tg.AuthAuthorizationSignUpRequired:
		return nil, &auth.SignUpRequired{TermsOfService: authorization.TermsOfService}
	default:
		//nolint:wrapcheck // a shape Telegram is not documented to return; nothing to wrap.
		return nil, errors.Newf("signing in with the emailed code: unexpected answer %T", result)
	}
}
