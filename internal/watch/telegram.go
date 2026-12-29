package watch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// longestMessage is what Telegram accepts, in characters.
const longestMessage = 4096

// Telegram sends the messages to a chat through a bot.
type Telegram struct {
	Token  string
	Chat   string
	Thread string // topic of a group; empty = the general one
	API    string // for the tests
	Wait   time.Duration
}

// Send sends the text and repeats twice when Telegram is not reachable or asks to wait. The errors never have the
// token.
func (t Telegram) Send(ctx context.Context, text string) error {
	if runes := []rune(text); len(runes) > longestMessage {
		text = string(runes[:longestMessage-1]) + "…"
	}
	message := map[string]any{"chat_id": t.Chat, "text": text, "link_preview_options": map[string]any{"is_disabled": true}}
	if t.Thread != "" {
		thread, err := strconv.Atoi(t.Thread)
		if err != nil {
			return errors.New("telegram: the topic must be a number")
		}
		message["message_thread_id"] = thread
	}
	body, err := json.Marshal(message)
	if err != nil {
		return err
	}
	wait := t.Wait
	if wait == 0 {
		wait = 5 * time.Second
	}
	for attempt := 1; ; attempt++ {
		again, err := t.post(ctx, body)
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

func (t Telegram) post(ctx context.Context, body []byte) (again bool, err error) {
	api := t.API
	if api == "" {
		api = "https://api.telegram.org"
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, api+"/bot"+t.Token+"/sendMessage", bytes.NewReader(body))
	if err != nil {
		return false, errors.New("telegram: the token is not valid")
	}
	request.Header.Set("Content-Type", "application/json")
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
