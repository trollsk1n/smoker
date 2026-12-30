package watch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Telegram sends the messages to a chat through a bot.
type Telegram struct {
	Token  string
	Chat   string
	Thread string // topic of a group; empty = the general one
	API    string // for the tests
	Wait   time.Duration
}

// Send sends the text and then the file. Each one is repeated twice when Telegram is not reachable or asks to wait.
// The errors never have the token.
func (t Telegram) Send(ctx context.Context, m Message) error {
	fields := map[string]string{"chat_id": t.Chat}
	if t.Thread != "" {
		if _, err := strconv.Atoi(t.Thread); err != nil {
			return errors.New("telegram: the topic must be a number")
		}
		fields["message_thread_id"] = t.Thread
	}
	text := maps.Clone(fields)
	text["text"], text["parse_mode"], text["link_preview_options"] = m.Text, "HTML", `{"is_disabled":true}`
	if err := t.call(ctx, "sendMessage", text, "", nil); err != nil || len(m.File) == 0 {
		return err
	}
	// People already know what happened: without the file the message is still a message, it must not come twice.
	fields["disable_notification"] = "true"
	if err := t.call(ctx, "sendDocument", fields, m.FileName, m.File); err != nil {
		return fmt.Errorf("%w: %w", ErrFile, err)
	}
	return nil
}

// ErrFile tells that the text was sent and the file was not.
var ErrFile = errors.New("the report was not sent")

func (t Telegram) call(ctx context.Context, method string, fields map[string]string, name string, file []byte) error {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for key, value := range fields {
		_ = form.WriteField(key, value) // a buffer does not fail
	}
	if file != nil {
		part, _ := form.CreateFormFile("document", name)
		_, _ = part.Write(file)
	}
	_ = form.Close()
	wait := t.Wait
	if wait == 0 {
		wait = 5 * time.Second
	}
	for attempt := 1; ; attempt++ {
		again, err := t.post(ctx, method, form.FormDataContentType(), body.Bytes())
		if err == nil || !again || attempt == 3 {
			return err
		}
		select {
		case <-time.After(wait * time.Duration(attempt)):
		case <-ctx.Done():
			return err
		}
	}
}

func (t Telegram) post(ctx context.Context, method, contentType string, body []byte) (again bool, err error) {
	api := t.API
	if api == "" {
		api = "https://api.telegram.org"
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, api+"/bot"+t.Token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return false, errors.New("telegram: the token is not valid")
	}
	request.Header.Set("Content-Type", contentType)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		// The text of url.Error has the address, and the token is a part of it.
		var address *url.Error
		if errors.As(err, &address) {
			err = address.Err
		}
		return true, fmt.Errorf("telegram: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusOK {
		return false, nil
	}
	var answer struct{ Description string }
	_ = json.NewDecoder(response.Body).Decode(&answer)
	return response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= 500,
		fmt.Errorf("telegram: %d %s", response.StatusCode, answer.Description)
}
