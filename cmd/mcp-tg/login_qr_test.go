package main

import (
	"bufio"
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram/auth/qrlogin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"rsc.io/qr"
)

func TestHasQRFlag(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want bool
	}{
		{"absent", []string{"mcp-tg", "login"}, false},
		{"present", []string{"mcp-tg", "login", "--qr"}, true},
		{"with insecure storage", []string{"mcp-tg", "login", "--insecure-storage", "--qr"}, true},
		{"prefix only", []string{"mcp-tg", "login", "--qrx"}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := hasQRFlag(tc.args); got != tc.want {
				t.Errorf("hasQRFlag(%v) = %v, want %v", tc.args, got, tc.want)
			}
		})
	}
}

// TestWriteQR_DrawsEveryModule reads the drawing back into modules and compares
// them with the encoder's, quiet zone included: a swapped half block or an
// off-by-one row would scan as a different code or not at all.
func TestWriteQR_DrawsEveryModule(t *testing.T) {
	const text = "tg://login?token=AQID"

	code, err := qr.Encode(text, qr.L)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}

	out := &bytes.Buffer{}
	if err := writeQR(out, text); err != nil {
		t.Fatalf("writeQR: %v", err)
	}

	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	side := code.Size + 2*qrQuietZone

	if want := (side + 1) / 2; len(lines) != want {
		t.Fatalf("got %d lines, want %d", len(lines), want)
	}

	for row, line := range lines {
		cells := []rune(line)
		if len(cells) != side {
			t.Fatalf("line %d has %d cells, want %d", row, len(cells), side)
		}

		for col, cell := range cells {
			x, y := col-qrQuietZone, 2*row-qrQuietZone
			if got, want := string(cell), halfBlock(!code.Black(x, y), !code.Black(x, y+1)); got != want {
				t.Fatalf("cell (%d,%d) = %q, want %q", col, row, got, want)
			}
		}
	}
}

func TestHalfBlock_FillsTheLightHalves(t *testing.T) {
	cases := map[[2]bool]string{
		{true, true}:   "█",
		{true, false}:  "▀",
		{false, true}:  "▄",
		{false, false}: " ",
	}

	for in, want := range cases {
		if got := halfBlock(in[0], in[1]); got != want {
			t.Errorf("halfBlock(%v, %v) = %q, want %q", in[0], in[1], got, want)
		}
	}
}

// runQRLogin drives gotd's QR login, as runLogin builds it, over the scripted
// API. The accepted token is signalled before the first export, which the
// latch in qrlogin.OnLoginToken keeps until the wait reads it.
func runQRLogin(
	t *testing.T, readPass func() (string, error), migrate func(context.Context, int) error, api scriptedAPI,
) (string, error) {
	t.Helper()

	out := &bytes.Buffer{}
	aut := &ttyAuthenticator{in: bufio.NewReader(strings.NewReader("")), out: out, readPass: readPass}

	accepted := make(chan struct{}, 1)
	accepted <- struct{}{}

	login := qrlogin.NewQR(tg.NewClient(api), 1, "hash", qrOptions(aut, migrate))
	err := qrAuth(t.Context(), login, accepted, aut)

	return out.String(), err
}

func loginToken() *tg.AuthLoginToken {
	return &tg.AuthLoginToken{Expires: int(time.Now().Add(time.Minute).Unix()), Token: []byte{1, 2, 3}}
}

func TestQRLogin_ShowsTheCodeAndSignsIn(t *testing.T) {
	exports := 0

	prompts, err := runQRLogin(t, nil, nil, func(req bin.Encoder) (bin.Encoder, error) {
		if _, ok := req.(*tg.AuthExportLoginTokenRequest); !ok {
			return nil, errors.Newf("unexpected request %T", req)
		}

		exports++
		if exports == 1 {
			return loginToken(), nil
		}

		return &tg.AuthLoginTokenSuccess{Authorization: &tg.AuthAuthorization{User: &tg.User{ID: 1}}}, nil
	})
	if err != nil {
		t.Fatalf("login: %v", err)
	}

	if !strings.Contains(prompts, "█") || !strings.Contains(prompts, "Link Desktop Device") {
		t.Errorf("prompts %q show no code or no place to scan it", prompts)
	}

	if strings.Contains(prompts, clearScreen) {
		t.Errorf("prompts clear a screen that is not a terminal")
	}
}

func TestQRLogin_ReadsThe2FAPasswordWithoutEcho(t *testing.T) {
	exports := 0
	asked := false

	readPass := func() (string, error) {
		asked = true

		return "secret", nil
	}

	errStop := errors.New("stop after the password")

	prompts, err := runQRLogin(t, readPass, nil, func(req bin.Encoder) (bin.Encoder, error) {
		switch req.(type) {
		case *tg.AuthExportLoginTokenRequest:
			exports++
			if exports == 1 {
				return loginToken(), nil
			}

			return nil, tgerr.New(401, "SESSION_PASSWORD_NEEDED")
		case *tg.AccountGetPasswordRequest:
			// The password is read before its SRP parameters are fetched;
			// stopping here keeps the test clear of the SRP arithmetic.
			return nil, errStop
		}

		return nil, errors.Newf("unexpected request %T", req)
	})

	if !asked {
		t.Fatal("SESSION_PASSWORD_NEEDED did not read the password")
	}

	if !strings.Contains(prompts, "2FA password (hidden)") {
		t.Errorf("prompts %q do not ask for the 2FA password", prompts)
	}

	if !errors.Is(err, errStop) {
		t.Errorf("login = %v, want the password check to have been sent", err)
	}
}

// TestQRLogin_FollowsTheAccountToItsDC covers an account on another DC: the
// export after the scan names that DC, and the token is imported there.
func TestQRLogin_FollowsTheAccountToItsDC(t *testing.T) {
	const accountDC = 4

	exports := 0
	migratedTo := 0
	migrated := []byte{4, 5, 6}

	migrate := func(_ context.Context, dcID int) error {
		migratedTo = dcID

		return nil
	}

	_, err := runQRLogin(t, nil, migrate, func(req bin.Encoder) (bin.Encoder, error) {
		switch r := req.(type) {
		case *tg.AuthExportLoginTokenRequest:
			exports++
			if exports == 1 {
				return loginToken(), nil
			}

			return &tg.AuthLoginTokenMigrateTo{DCID: accountDC, Token: migrated}, nil
		case *tg.AuthImportLoginTokenRequest:
			if migratedTo != accountDC {
				return nil, errors.Newf("token imported before migrating, on DC %d", migratedTo)
			}

			if !bytes.Equal(r.Token, migrated) {
				return nil, errors.Newf("imported token %v, want %v", r.Token, migrated)
			}

			return &tg.AuthLoginTokenSuccess{Authorization: &tg.AuthAuthorization{User: &tg.User{ID: 1}}}, nil
		}

		return nil, errors.Newf("unexpected request %T", req)
	})
	if err != nil {
		t.Fatalf("login: %v", err)
	}

	if migratedTo != accountDC {
		t.Errorf("migrated to DC %d, want %d", migratedTo, accountDC)
	}
}

func TestShowQR_ClearsATerminalBeforeTheCode(t *testing.T) {
	out := &bytes.Buffer{}
	aut := &ttyAuthenticator{out: out, redraw: true}

	if err := aut.ShowQR(t.Context(), qrlogin.NewToken([]byte{1, 2, 3}, int(time.Now().Add(time.Minute).Unix()))); err != nil {
		t.Fatalf("ShowQR: %v", err)
	}

	if !strings.HasPrefix(out.String(), clearScreen) {
		t.Errorf("output %q does not start by clearing the screen", out.String())
	}

	if !strings.Contains(out.String(), "█") {
		t.Errorf("output %q has no code after the clear", out.String())
	}
}
