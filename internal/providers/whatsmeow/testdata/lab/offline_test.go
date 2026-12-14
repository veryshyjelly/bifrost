package main

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestOfflineConfirmation(t *testing.T) {
	var l listener
	if authorized("history-offline", strings.NewReader("REQUEST ONE SECONDARY HISTORY PAGE\n"), io.Discard) || l.prepareOffline(t.Context(), strings.NewReader("yes\n"), io.Discard) || l.offline != nil {
		t.Fatal("accepted wrong confirmation")
	}
	in, answer := io.Pipe()
	defer in.Close()
	defer answer.Close()
	prompt, console := io.Pipe()
	defer prompt.Close()
	defer console.Close()
	ready := make(chan bool, 1)
	go func() { ready <- l.prepareOffline(t.Context(), in, console) }()
	r := bufio.NewReader(prompt)
	r.ReadString('\n')
	line, err := r.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	_, challenge, ok := strings.Cut(line, "type: ")
	if !ok || !strings.HasPrefix(challenge, "CONNECT AND REQUEST ONCE ") {
		t.Fatal("missing challenge")
	}
	if _, err = io.WriteString(answer, challenge); err != nil {
		t.Fatal(err)
	}
	if !<-ready || l.offline == nil || l.offline.before.IsZero() {
		t.Fatal("missing cutoff")
	}
}

func TestOfflineCatchup(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"complete", ""}, {"missing completion", "offline-sync-incomplete"}, {"after cutoff", "stopped-before-request"}, {"before preparation", "stopped-before-request"}, {"missing marker", "stopped-before-request"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				now := time.Now()
				peer := types.NewJID("123", types.HiddenUserServer)
				l := listener{since: now.Add(-30 * time.Second), offline: &offlineSync{before: now, done: make(chan struct{})}, marks: make(chan marker, 3), codes: [3]string{"private1", "private2", "private3"}}
				for i, code := range l.codes {
					ts := now.Add(time.Duration(i-3) * 5 * time.Second)
					if i == 2 {
						switch tc.name {
						case "after cutoff":
							ts = now
						case "before preparation":
							ts = l.since.Add(-time.Second)
						case "missing marker":
							continue
						}
					}
					l.message(&events.Message{Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: peer, Sender: peer}, Timestamp: ts, ID: code}, Message: &waE2E.Message{Conversation: proto.String(code)}})
				}
				if tc.name != "missing completion" {
					time.AfterFunc(time.Second, func() { l.offline.complete(); l.offline.complete() })
				}
				var out bytes.Buffer
				a, got := l.collectMarkers(context.Background(), &out)
				l.offline.report(&out)
				if got != tc.want || strings.Contains(out.String(), "private") {
					t.Fatal("unexpected outcome", got)
				}
				if got == "" {
					if time.Since(now) != time.Second || a[2].ID != l.codes[2] {
						t.Fatal("did not wait for catchup")
					}
				} else if time.Since(now) != 90*time.Second {
					t.Fatal("wrong timeout")
				}
			})
		})
	}
}
