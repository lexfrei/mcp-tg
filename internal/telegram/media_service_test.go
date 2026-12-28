package telegram

import (
	"context"
	"os"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram/downloader"
	"github.com/gotd/td/tg"
)

type serviceMediaInvoker struct{ message tg.MessageClass }

func (s *serviceMediaInvoker) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	switch input.(type) {
	case *tg.MessagesGetMessagesRequest:
		return encodeAndDecode(&tg.MessagesMessages{Messages: []tg.MessageClass{s.message}}, output)
	case *tg.UploadGetFileRequest:
		return encodeAndDecode(&tg.UploadFile{Type: &tg.StorageFileJpeg{}, Bytes: []byte{1, 2, 3}}, output)
	default:
		return errors.Wrapf(errUnexpectedRequest, "%T", input)
	}
}

func serviceWrapper(owner int64, action tg.MessageActionClass) *Wrapper {
	wrapper := newWrapperWithInvoker(&serviceMediaInvoker{message: &tg.MessageService{
		ID: 10, PeerID: &tg.PeerUser{UserID: owner}, Action: action,
	}})
	wrapper.down = downloader.NewDownloader()

	return wrapper
}

func newChatPhoto() *tg.MessageActionChatEditPhoto {
	return &tg.MessageActionChatEditPhoto{Photo: &tg.Photo{
		ID: 4, FileReference: []byte{1},
		Sizes: []tg.PhotoSizeClass{&tg.PhotoSize{Type: "x", W: 640, H: 640, Size: 3}},
	}}
}

func TestMedia_ReadsTheNewChatPhoto(t *testing.T) {
	wrapper := serviceWrapper(mediaPeer.ID, newChatPhoto())

	info, err := wrapper.GetMediaInfo(t.Context(), mediaPeer, 10)
	if err != nil || info.Type != MessageTypePhoto || info.Width != 640 {
		t.Errorf("GetMediaInfo = %+v, %v; want a 640px photo", info, err)
	}

	image, err := wrapper.ViewMedia(t.Context(), mediaPeer, 10, 5000)
	if err != nil || len(image.Data) != 3 {
		t.Errorf("ViewMedia = %+v, %v; want the photo bytes", image, err)
	}

	path, err := wrapper.DownloadMedia(t.Context(), mediaPeer, 10, t.TempDir(), DownloadOpts{})
	if err != nil {
		t.Fatalf("DownloadMedia: %v", err)
	}

	data, readErr := os.ReadFile(path)
	if readErr != nil || len(data) != 3 {
		t.Errorf("downloaded %q = %d bytes, %v", path, len(data), readErr)
	}
}

func TestMedia_ReadsASuggestedProfilePhoto(t *testing.T) {
	wrapper := serviceWrapper(mediaPeer.ID, &tg.MessageActionSuggestProfilePhoto{Photo: newChatPhoto().Photo})

	info, err := wrapper.GetMediaInfo(t.Context(), mediaPeer, 10)
	if err != nil || info.Type != MessageTypePhoto || info.Width != 640 {
		t.Errorf("GetMediaInfo = %+v, %v; want a 640px photo", info, err)
	}
}

func TestMedia_ServiceMessageWithoutAPhoto(t *testing.T) {
	for name, action := range map[string]tg.MessageActionClass{
		"a pin":                 &tg.MessageActionPinMessage{},
		"empty photo":           &tg.MessageActionChatEditPhoto{Photo: &tg.PhotoEmpty{ID: 4}},
		"empty suggested photo": &tg.MessageActionSuggestProfilePhoto{Photo: &tg.PhotoEmpty{ID: 4}},
	} {
		wrapper := serviceWrapper(mediaPeer.ID, action)

		_, err := wrapper.GetMediaInfo(t.Context(), mediaPeer, 10)
		if !errors.Is(err, ErrNoMedia) {
			t.Errorf("%s: GetMediaInfo err = %v, want ErrNoMedia", name, err)
		}

		_, err = wrapper.ViewMedia(t.Context(), mediaPeer, 10, 5000)
		if !errors.Is(err, ErrNothingToView) {
			t.Errorf("%s: ViewMedia err = %v, want ErrNothingToView", name, err)
		}

		_, err = wrapper.DownloadMedia(t.Context(), mediaPeer, 10, t.TempDir(), DownloadOpts{})
		if !errors.Is(err, ErrNoDownloadableMedia) {
			t.Errorf("%s: DownloadMedia err = %v, want ErrNoDownloadableMedia", name, err)
		}
	}
}

func TestMedia_RefusesTheChatPhotoOfAnotherChat(t *testing.T) {
	wrapper := serviceWrapper(mediaPeer.ID+1, newChatPhoto())

	_, infoErr := wrapper.GetMediaInfo(t.Context(), mediaPeer, 10)
	_, viewErr := wrapper.ViewMedia(t.Context(), mediaPeer, 10, 5000)
	_, downloadErr := wrapper.DownloadMedia(t.Context(), mediaPeer, 10, t.TempDir(), DownloadOpts{})

	for name, err := range map[string]error{"info": infoErr, "view": viewErr, "download": downloadErr} {
		if !errors.Is(err, errMessageNotFound) {
			t.Errorf("%s: err = %v, want the message not found", name, err)
		}
	}
}

// Polls, buttons and transcription read an ordinary message only.
func TestGetRawMessage_RefusesWhatItCannotReturn(t *testing.T) {
	for name, tc := range map[string]struct {
		wrapper *Wrapper
		want    error
	}{
		"service message": {serviceWrapper(mediaPeer.ID, newChatPhoto()), errMessageNotFound},
		"failed read": {
			newWrapperWithInvoker(&scopeInvoker{readErr: errUnexpectedRequest}), errUnexpectedRequest,
		},
	} {
		msg, err := tc.wrapper.getRawMessage(t.Context(), mediaPeer, 10)
		if !errors.Is(err, tc.want) || msg != nil {
			t.Errorf("%s: getRawMessage = %+v, %v; want only %v", name, msg, err, tc.want)
		}
	}
}
