package main

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/telegram/auth/qrlogin"
	"rsc.io/qr"
)

// qrFlag makes `login` sign in by a QR code scanned from an app where the
// account is already logged in, instead of by phone and code. No login code is
// sent, so it works when the code does not arrive.
const qrFlag = "--qr"

// hasQRFlag reports whether `--qr` was passed to `login`.
func hasQRFlag(args []string) bool {
	return slices.Contains(args, qrFlag)
}

// qrQuietZone is the light margin around the code, in modules, as the QR
// specification asks.
const qrQuietZone = 4

// clearScreen moves the cursor home and clears the terminal, so a refreshed
// code replaces the expired one instead of stacking under it.
const clearScreen = "\033[H\033[2J"

// qrOptions configures gotd's QR login: a 2FA password is read from the
// terminal without echo, like the phone login reads it, and an account on
// another DC is followed there by migrate.
func qrOptions(aut *ttyAuthenticator, migrate func(ctx context.Context, dcID int) error) qrlogin.Options {
	return qrlogin.Options{Migrate: migrate, Password: aut.Password}
}

// qrAuth shows login tokens until one is accepted. gotd exports a new token
// each time the shown one expires.
func qrAuth(ctx context.Context, login qrlogin.QR, loggedIn qrlogin.LoggedIn, aut *ttyAuthenticator) error {
	_, err := login.Auth(ctx, loggedIn, aut.ShowQR)

	return errors.Wrap(err, "QR login")
}

// ShowQR draws the login token as a QR code, with where to scan it.
func (a *ttyAuthenticator) ShowQR(_ context.Context, token qrlogin.Token) error {
	out := a.out
	if a.redraw {
		fmt.Fprint(out, clearScreen)
	}

	if err := writeQR(out, token.URL()); err != nil {
		return err
	}

	fmt.Fprint(out, qrHint(token.Expires()))

	return nil
}

// qrHint says where to scan the code and when it is replaced.
func qrHint(expires time.Time) string {
	return "\nScan it in a Telegram app logged in to the account: Settings > Devices > Link Desktop Device.\n" +
		"The code expires at " + expires.Format(time.TimeOnly) + ", then a new one is shown.\n"
}

// writeQR draws text as a QR code in half blocks, two module rows per line.
// Light modules are the filled ones, so the code reads right on a dark
// terminal background.
func writeQR(w io.Writer, text string) error {
	code, err := qr.Encode(text, qr.L)
	if err != nil {
		return errors.Wrap(err, "encoding QR code")
	}

	// Black is false outside the code, which makes the quiet zone light.
	light := func(x, y int) bool { return !code.Black(x, y) }

	var out strings.Builder

	for y := -qrQuietZone; y < code.Size+qrQuietZone; y += 2 {
		for x := -qrQuietZone; x < code.Size+qrQuietZone; x++ {
			out.WriteString(halfBlock(light(x, y), light(x, y+1)))
		}

		out.WriteByte('\n')
	}

	_, err = io.WriteString(w, out.String())

	return errors.Wrap(err, "writing QR code")
}

// halfBlock is one character cell: the top and bottom module, filled when light.
func halfBlock(top, bottom bool) string {
	switch {
	case top && bottom:
		return "█"
	case top:
		return "▀"
	case bottom:
		return "▄"
	default:
		return " "
	}
}
