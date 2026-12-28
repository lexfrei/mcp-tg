package telegram

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram/downloader"
	"github.com/gotd/td/tg"
)

const (
	downloadPart = 512 * 1024
	downloadName = "video.mp4"
)

// downloadInvoker serves one document part by part. beforePart runs ahead of
// each answer, so a test can fail, cancel or tamper in mid-download.
type downloadInvoker struct {
	content    []byte
	name       string
	beforePart func(offset int64) error
}

func (d *downloadInvoker) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	switch req := input.(type) {
	case *tg.MessagesGetMessagesRequest:
		doc := docWithName(7, d.name)
		doc.Size = int64(len(d.content))

		return encodeAndDecode(&tg.MessagesMessages{Messages: []tg.MessageClass{&tg.Message{
			ID: 10, PeerID: &tg.PeerUser{UserID: mediaPeer.ID}, Media: &tg.MessageMediaDocument{Document: doc},
		}}}, output)
	case *tg.UploadGetFileRequest:
		if d.beforePart != nil {
			err := d.beforePart(req.Offset)
			if err != nil {
				return err
			}
		}

		size := int64(len(d.content))
		start := min(req.Offset, size)
		end := min(start+int64(req.Limit), size)

		return encodeAndDecode(&tg.UploadFile{Type: &tg.StorageFileMp4{}, Bytes: d.content[start:end]}, output)
	default:
		return errors.Wrapf(errUnexpectedRequest, "%T", input)
	}
}

func newDownloadInvoker() *downloadInvoker {
	return &downloadInvoker{content: bytes.Repeat([]byte("abcd"), downloadPart/2), name: downloadName}
}

func downloadWrapper(inv *downloadInvoker) *Wrapper {
	wrapper := newWrapperWithInvoker(inv)
	wrapper.down = downloader.NewDownloader()

	return wrapper
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("reading %s: %v", dir, err)
	}

	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}

	return names
}

func assertFileContent(t *testing.T, path string, want []byte) {
	t.Helper()

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}

	if !bytes.Equal(got, want) {
		t.Errorf("%s holds %d bytes, want the expected %d", path, len(got), len(want))
	}
}

func TestDownloadMedia_LeavesOnlyTheFinalFile(t *testing.T) {
	dir := t.TempDir()
	inv := newDownloadInvoker()
	inv.beforePart = func(int64) error {
		_, err := os.Lstat(filepath.Join(dir, downloadName))
		if !os.IsNotExist(err) {
			t.Errorf("final name exists during the download: Lstat err = %v", err)
		}

		return nil
	}

	path, err := downloadWrapper(inv).DownloadMedia(t.Context(), mediaPeer, 10, dir, DownloadOpts{})
	if err != nil {
		t.Fatalf("DownloadMedia: %v", err)
	}

	assertFileContent(t, path, inv.content)

	if names := dirNames(t, dir); len(names) != 1 || names[0] != downloadName {
		t.Errorf("directory holds %q, want only %q", names, downloadName)
	}
}

func TestDownloadMedia_FailureLeavesNoFile(t *testing.T) {
	dir := t.TempDir()
	inv := newDownloadInvoker()
	inv.beforePart = func(offset int64) error {
		if offset > 0 {
			return errUnexpectedRequest
		}

		return nil
	}

	_, err := downloadWrapper(inv).DownloadMedia(t.Context(), mediaPeer, 10, dir, DownloadOpts{})
	if !errors.Is(err, errUnexpectedRequest) {
		t.Fatalf("err = %v, want the failed part's error", err)
	}

	if names := dirNames(t, dir); len(names) != 0 {
		t.Errorf("a failed download left %q", names)
	}
}

func TestDownloadMedia_CancellationLeavesNoFile(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	inv := newDownloadInvoker()
	inv.beforePart = func(offset int64) error {
		if offset > 0 {
			cancel()

			return ctx.Err()
		}

		return nil
	}

	_, err := downloadWrapper(inv).DownloadMedia(ctx, mediaPeer, 10, dir, DownloadOpts{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}

	if names := dirNames(t, dir); len(names) != 0 {
		t.Errorf("a cancelled download left %q", names)
	}
}

func TestDownloadMedia_ReplacesAnExistingFileOnlyOnSuccess(t *testing.T) {
	dir := t.TempDir()
	final := filepath.Join(dir, downloadName)
	old := []byte("the earlier file")

	err := os.WriteFile(final, old, 0o600)
	if err != nil {
		t.Fatalf("writing the earlier file: %v", err)
	}

	inv := newDownloadInvoker()
	inv.beforePart = func(int64) error { return errUnexpectedRequest }

	_, err = downloadWrapper(inv).DownloadMedia(t.Context(), mediaPeer, 10, dir, DownloadOpts{})
	if err == nil {
		t.Fatal("DownloadMedia succeeded, want the part's error")
	}

	assertFileContent(t, final, old)

	inv.beforePart = nil

	_, err = downloadWrapper(inv).DownloadMedia(t.Context(), mediaPeer, 10, dir, DownloadOpts{})
	if err != nil {
		t.Fatalf("DownloadMedia: %v", err)
	}

	assertFileContent(t, final, inv.content)
	assertPerm(t, final, 0o600)
}

func assertPerm(t *testing.T, path string, want os.FileMode) {
	t.Helper()

	if runtime.GOOS == "windows" {
		return
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}

	if info.Mode().Perm() != want {
		t.Errorf("%s has mode %v, want %v", path, info.Mode().Perm(), want)
	}
}

func TestDownloadMedia_NewFileGetsTheDefaultMode(t *testing.T) {
	reference, err := os.Create(filepath.Join(t.TempDir(), "reference"))
	if err != nil {
		t.Fatalf("creating a file: %v", err)
	}

	defer func() { _ = reference.Close() }()

	info, err := reference.Stat()
	if err != nil {
		t.Fatalf("stat: %v", err)
	}

	path, err := downloadWrapper(newDownloadInvoker()).DownloadMedia(
		t.Context(), mediaPeer, 10, t.TempDir(), DownloadOpts{})
	if err != nil {
		t.Fatalf("DownloadMedia: %v", err)
	}

	assertPerm(t, path, info.Mode().Perm())
}

// plantSymlink puts a link to outside at path, replacing what is there.
func plantSymlink(t *testing.T, outside, path string) {
	t.Helper()

	err := os.RemoveAll(path)
	if err != nil {
		t.Errorf("clearing %s: %v", path, err)
	}

	err = os.Symlink(outside, path)
	if err != nil {
		t.Errorf("planting a symlink: %v", err)
	}
}

func TestDownloadMedia_RefusesASymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation needs privileges on Windows")
	}

	for name, tc := range map[string]struct {
		before bool
		target func(dir string) string
	}{
		"at the final name beforehand": {true, func(dir string) string { return filepath.Join(dir, downloadName) }},
		"at the final name meanwhile":  {false, func(dir string) string { return filepath.Join(dir, downloadName) }},
		"at the temporary name": {false, func(dir string) string {
			names := dirNames(t, dir)
			if len(names) != 1 {
				t.Errorf("directory holds %q during the download, want one temporary file", names)

				return filepath.Join(dir, "absent")
			}

			return filepath.Join(dir, names[0])
		}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			outside := writeTempFile(t, "outside", 3)
			inv := newDownloadInvoker()

			if tc.before {
				plantSymlink(t, outside, tc.target(dir))
			} else {
				inv.beforePart = func(offset int64) error {
					if offset > 0 && offset < int64(len(inv.content)) {
						plantSymlink(t, outside, tc.target(dir))
					}

					return nil
				}
			}

			_, err := downloadWrapper(inv).DownloadMedia(t.Context(), mediaPeer, 10, dir, DownloadOpts{})
			if err == nil || !strings.Contains(err.Error(), "symlink") {
				t.Errorf("err = %v, want a symlink refusal", err)
			}

			assertFileContent(t, outside, make([]byte, 3))
		})
	}
}

// The final name is only written at the end, so a name that can never be
// written must be refused before the transfer rather than after it.
func TestDownloadMedia_RefusesAnUnusableNameBeforeTheTransfer(t *testing.T) {
	for name, fileName := range map[string]string{
		"a directory": "taken",
		"too long":    strings.Repeat("n", 300),
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()

			err := os.Mkdir(filepath.Join(dir, "taken"), 0o700)
			if err != nil {
				t.Fatalf("creating a directory: %v", err)
			}

			inv := newDownloadInvoker()
			inv.name = fileName
			inv.beforePart = func(int64) error {
				t.Error("a part was requested")

				return errUnexpectedRequest
			}

			_, err = downloadWrapper(inv).DownloadMedia(t.Context(), mediaPeer, 10, dir, DownloadOpts{})
			if err == nil {
				t.Error("DownloadMedia succeeded, want a refusal")
			}

			if names := dirNames(t, dir); len(names) != 1 {
				t.Errorf("directory holds %q, want only the directory", names)
			}
		})
	}
}

func TestDownloadMedia_ReportsByteProgress(t *testing.T) {
	inv := newDownloadInvoker()
	capture := &progressCapture{}

	_, err := downloadWrapper(inv).DownloadMedia(
		t.Context(), mediaPeer, 10, t.TempDir(), DownloadOpts{Progress: capture.cb})
	if err != nil {
		t.Fatalf("DownloadMedia: %v", err)
	}

	size := int64(len(inv.content))

	calls := capture.snapshot()
	if len(calls) < 2 || calls[0] != [2]int64{downloadPart, size} {
		t.Errorf("progress = %v, want the first part reported against %d", calls, size)
	}

	assertFinalProgress(t, calls, size)
}

func TestMediaByteSize(t *testing.T) {
	doc := docWithName(7, downloadName)
	doc.Size = 42

	photo := func(sizes ...tg.PhotoSizeClass) *tg.MessageMediaPhoto {
		return &tg.MessageMediaPhoto{Photo: &tg.Photo{ID: 4, Sizes: sizes}}
	}

	for name, tc := range map[string]struct {
		media tg.MessageMediaClass
		want  int64
	}{
		"document": {&tg.MessageMediaDocument{Document: doc}, 42},
		"photo": {photo(
			&tg.PhotoSize{Type: "m", Size: 5}, &tg.PhotoSizeProgressive{Type: "y", Sizes: []int{6, 9}},
		), 9},
		"photo without a sized variant": {photo(&tg.PhotoStrippedSize{Type: "i"}), 0},
	} {
		t.Run(name, func(t *testing.T) {
			location, _ := extractMediaLocation(tc.media)
			if got := mediaByteSize(tc.media, location); got != tc.want {
				t.Errorf("mediaByteSize = %d, want %d", got, tc.want)
			}
		})
	}
}

// A rename asks only the directory for permission, so it would replace a file
// its owner made read-only.
func TestDownloadMedia_RefusesToReplaceAReadOnlyFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may write to a read-only file")
	}

	dir := t.TempDir()
	final := filepath.Join(dir, downloadName)
	old := []byte("keep")

	err := os.WriteFile(final, old, 0o400)
	if err != nil {
		t.Fatalf("writing the earlier file: %v", err)
	}

	inv := newDownloadInvoker()
	inv.beforePart = func(int64) error {
		t.Error("a part was requested")

		return nil
	}

	_, err = downloadWrapper(inv).DownloadMedia(t.Context(), mediaPeer, 10, dir, DownloadOpts{})
	if !errors.Is(err, os.ErrPermission) {
		t.Errorf("err = %v, want a permission error", err)
	}

	assertFileContent(t, final, old)

	if names := dirNames(t, dir); len(names) != 1 {
		t.Errorf("directory holds %q, want only the earlier file", names)
	}
}

// The null device stands in for a mount that refuses every chmod: anyone may
// open it for writing, only root may change its mode.
func TestCopyMode_RefusedChmodFailsOnlyWhenItWouldWiden(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a file this process may write to but not chmod")
	}

	device, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("opening the null device: %v", err)
	}

	defer func() { _ = device.Close() }()

	for mode, refused := range map[os.FileMode]bool{0o600: true, 0o666: false, 0o777: false} {
		replaced := writeTempFile(t, "replaced", 1)

		err = os.Chmod(replaced, mode)
		if err != nil {
			t.Fatalf("chmod: %v", err)
		}

		err = copyMode(device, replaced)
		if (err != nil) != refused {
			t.Errorf("replacing a file of mode %v: err = %v, want refused = %v", mode, err, refused)
		}
	}
}

func TestCreateTemporary_IsNeverWiderThanTheReplacedFile(t *testing.T) {
	file, err := createTemporary(writeTempFile(t, "private", 1))
	if err != nil {
		t.Fatalf("createTemporary: %v", err)
	}

	_ = file.Close()

	assertPerm(t, file.Name(), 0o600)
}

// The umask narrows the mode a file is created with, so only the chmod gives a
// replacement the group write bit back.
func TestDownloadMedia_KeepsAModeTheUmaskWouldNarrow(t *testing.T) {
	const mode = 0o666

	dir := t.TempDir()
	final := filepath.Join(dir, downloadName)

	err := os.WriteFile(final, []byte("old"), mode)
	if err != nil {
		t.Fatalf("writing the earlier file: %v", err)
	}

	err = os.Chmod(final, mode)
	if err != nil {
		t.Fatalf("chmod: %v", err)
	}

	_, err = downloadWrapper(newDownloadInvoker()).DownloadMedia(
		t.Context(), mediaPeer, 10, dir, DownloadOpts{})
	if err != nil {
		t.Fatalf("DownloadMedia: %v", err)
	}

	assertPerm(t, final, mode)
}
