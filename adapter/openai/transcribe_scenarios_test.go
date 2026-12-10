package openai_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/adapter/openai"
	"github.com/victorzhuk/gohan/core/types"
)

const (
	transcribeProfileName   = "acme-transcribe"
	transcribeDeclaredModel = "gpt-transcribe"
	transcribeServedModel   = "served-transcribe-1"
	transcribeKeyID         = "transcribe-key-1"
)

func transcribeProfile() types.ModelProfile {
	return types.ModelProfile{
		Name:     transcribeProfileName,
		Version:  transcribeDeclaredModel,
		Endpoint: "transcribe.test/v1",
		Keys:     types.PlatformKey,
		Pricing:  types.Pricing{AudioSecond: 0.000075},
	}
}

func buildTranscriber(t *testing.T, profile types.ModelProfile, keys types.ProviderKeySource, transport openai.Transport, endpoint string, blobs openai.BlobReader) *openai.ProviderTranscriber {
	t.Helper()
	e, err := openai.NewTranscriber(openai.TranscribeConfig{
		Profile:   profile,
		Endpoint:  endpoint,
		Transport: transport,
		Keys:      keys,
		Blobs:     blobs,
	})
	if err != nil {
		t.Fatalf("build transcriber: %v", err)
	}
	return e
}

// transcribeCapture records what the transcriptions endpoint received, in
// request order.
type transcribeCapture struct {
	mu      sync.Mutex
	n       int
	bodies  [][]byte
	headers []http.Header
}

func (c *transcribeCapture) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

func (c *transcribeCapture) request(i int) ([]byte, http.Header) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bodies[i], c.headers[i]
}

// serveTranscribe scripts the endpoint: respond maps the running request
// number to the reply.
func serveTranscribe(t *testing.T, respond func(n int, body []byte) (status int, header http.Header, payload any)) (*transcribeCapture, *httptest.Server) {
	t.Helper()
	cap := &transcribeCapture{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		cap.mu.Lock()
		cap.n++
		n := cap.n
		cap.bodies = append(cap.bodies, body)
		cap.headers = append(cap.headers, r.Header.Clone())
		cap.mu.Unlock()
		status, header, payload := respond(n, body)
		for k, vs := range header {
			for _, v := range vs {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(status)
		switch p := payload.(type) {
		case nil:
		case string:
			_, _ = io.WriteString(w, p)
		case []byte:
			_, _ = w.Write(p)
		default:
			_ = json.NewEncoder(w).Encode(payload)
		}
	}))
	t.Cleanup(server.Close)
	return cap, server
}

// transcribeOK builds a success payload: the text, one detected language and
// a 12-second duration usage under the served model.
func transcribeOK(model string) map[string]any {
	return map[string]any{
		"text":      "transcribed text",
		"languages": []any{map[string]any{"code": "en"}},
		"usage":     map[string]any{"type": "duration", "seconds": 12},
		"model":     model,
	}
}

func transcribeErrBody(message, code string) map[string]any {
	errObj := map[string]any{"message": message}
	if code != "" {
		errObj["code"] = code
	}
	return map[string]any{"error": errObj}
}

// parseTranscribeForm decodes one captured multipart body: the value fields
// plus the file part with its headers.
func parseTranscribeForm(t *testing.T, cap *transcribeCapture, i int) *multipart.Form {
	t.Helper()
	body, header := cap.request(i)
	mediaType, params, err := mime.ParseMediaType(header.Get("Content-Type"))
	if err != nil {
		t.Fatalf("parse request content type: %v", err)
	}
	if !strings.HasPrefix(mediaType, "multipart/") {
		t.Fatalf("request content type %q, want multipart", mediaType)
	}
	form, err := multipart.NewReader(bytes.NewReader(body), params["boundary"]).ReadForm(16 << 20)
	if err != nil {
		t.Fatalf("decode multipart body: %v", err)
	}
	t.Cleanup(func() { _ = form.RemoveAll() })
	return form
}

func transcribeClassErr(t *testing.T, err error) *types.ModelError {
	t.Helper()
	me, ok := errors.AsType[*types.ModelError](err)
	if !ok {
		t.Fatalf("error is %T (%v), want *types.ModelError", err, err)
	}
	return me
}

var errBlobStoreOffline = errors.New("blob store offline")

type blobReader struct {
	blobs map[string][]byte
	err   error
	calls []string
}

func (r *blobReader) Get(_ context.Context, ref string) ([]byte, error) {
	r.calls = append(r.calls, ref)
	if r.err != nil {
		return nil, r.err
	}
	return r.blobs[ref], nil
}

func TestTranscriberScenarios(t *testing.T) {
	t.Run("model.transcribe-blob-resolved", func(t *testing.T) {
		audio := []byte("wav-bytes")
		cap, server := serveTranscribe(t, func(_ int, _ []byte) (int, http.Header, any) {
			return http.StatusOK, nil, transcribeOK(transcribeDeclaredModel)
		})
		reader := &blobReader{blobs: map[string][]byte{"ref-1": audio}}
		e := buildTranscriber(t, transcribeProfile(), simpleKeys(transcribeKeyID, tenantToken("transcribe")), server.Client(), server.URL, reader)

		resp, err := e.Transcribe(t.Context(), types.TranscribeRequest{
			Audio: types.Audio{MIME: "audio/wav", Blob: types.Blob{Ref: "ref-1"}},
		})
		if err != nil {
			t.Fatalf("transcribe a blob ref: %v", err)
		}
		if resp.Text != "transcribed text" {
			t.Errorf("text %q, want the provider transcript", resp.Text)
		}
		if !slices.Equal(reader.calls, []string{"ref-1"}) {
			t.Errorf("reader saw %v, want exactly the request's ref", reader.calls)
		}
		if n := cap.count(); n != 1 {
			t.Fatalf("%d wire requests, want 1", n)
		}
		form := parseTranscribeForm(t, cap, 0)
		parts := form.File["file"]
		if len(parts) != 1 {
			t.Fatalf("%d file parts, want the resolved audio on one file part", len(parts))
		}
		fh, err := parts[0].Open()
		if err != nil {
			t.Fatalf("open file part: %v", err)
		}
		sent, err := io.ReadAll(fh)
		_ = fh.Close()
		if err != nil {
			t.Fatalf("read file part: %v", err)
		}
		if !bytes.Equal(sent, audio) {
			t.Errorf("file part carries %d bytes, want the %d resolved bytes", len(sent), len(audio))
		}

		noReader := buildTranscriber(t, transcribeProfile(), simpleKeys(transcribeKeyID, tenantToken("transcribe")), server.Client(), server.URL, nil)
		_, err = noReader.Transcribe(t.Context(), types.TranscribeRequest{
			Audio: types.Audio{MIME: "audio/wav", Blob: types.Blob{Ref: "ref-1"}},
		})
		if me := transcribeClassErr(t, err); me.Class != types.ClassPermanent {
			t.Errorf("class %d without a blob reader, want %d", me.Class, types.ClassPermanent)
		}

		_, err = e.Transcribe(t.Context(), types.TranscribeRequest{
			Audio: types.Audio{MIME: "audio/wav", Data: audio, Blob: types.Blob{Ref: "ref-1"}},
		})
		if me := transcribeClassErr(t, err); me.Class != types.ClassPermanent {
			t.Errorf("class %d with both sources, want %d", me.Class, types.ClassPermanent)
		}
		_, err = e.Transcribe(t.Context(), types.TranscribeRequest{
			Audio: types.Audio{MIME: "audio/wav"},
		})
		if me := transcribeClassErr(t, err); me.Class != types.ClassPermanent {
			t.Errorf("class %d with no source, want %d", me.Class, types.ClassPermanent)
		}

		failing := &blobReader{err: errBlobStoreOffline}
		ef := buildTranscriber(t, transcribeProfile(), simpleKeys(transcribeKeyID, tenantToken("transcribe")), server.Client(), server.URL, failing)
		_, err = ef.Transcribe(t.Context(), types.TranscribeRequest{
			Audio: types.Audio{MIME: "audio/wav", Blob: types.Blob{Ref: "ref-x"}},
		})
		if me := transcribeClassErr(t, err); me.Class != types.ClassTransient {
			t.Errorf("class %d on a failing reader, want %d", me.Class, types.ClassTransient)
		}
		if !errors.Is(err, errBlobStoreOffline) {
			t.Errorf("error %v, want the reader error wrapped", err)
		}
		if n := cap.count(); n != 1 {
			t.Errorf("%d wire requests after the failures, want 1: every refusal stayed before transport", n)
		}
	})

	t.Run("model.transcribe-url-refused", func(t *testing.T) {
		cap, server := serveTranscribe(t, func(_ int, _ []byte) (int, http.Header, any) {
			return http.StatusOK, nil, transcribeOK(transcribeDeclaredModel)
		})
		reader := &blobReader{blobs: map[string][]byte{"ref-1": []byte("bytes")}}
		e := buildTranscriber(t, transcribeProfile(), simpleKeys(transcribeKeyID, tenantToken("transcribe")), server.Client(), server.URL, reader)
		for _, tc := range []struct {
			name  string
			audio types.Audio
		}{
			{"alone", types.Audio{MIME: "audio/wav", URL: "https://audio.invalid/capture.wav"}},
			{"with data", types.Audio{MIME: "audio/wav", URL: "https://audio.invalid/capture.wav", Data: []byte("bytes")}},
			{"with a blob ref", types.Audio{MIME: "audio/wav", URL: "https://audio.invalid/capture.wav", Blob: types.Blob{Ref: "ref-1"}}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, err := e.Transcribe(t.Context(), types.TranscribeRequest{Audio: tc.audio})
				if me := transcribeClassErr(t, err); me.Class != types.ClassPermanent {
					t.Errorf("class %d, want %d", me.Class, types.ClassPermanent)
				}
				if len(reader.calls) != 0 {
					t.Errorf("reader saw %v, want no blob read", reader.calls)
				}
				if n := cap.count(); n != 0 {
					t.Errorf("%d wire requests, want 0", n)
				}
			})
		}
	})

	t.Run("model.transcribe-audio-cap", func(t *testing.T) {
		cap, server := serveTranscribe(t, func(_ int, _ []byte) (int, http.Header, any) {
			return http.StatusOK, nil, transcribeOK(transcribeDeclaredModel)
		})
		capped := transcribeProfile()
		capped.Caps.Speech.MaxAudioBytes = 8
		e := buildTranscriber(t, capped, simpleKeys(transcribeKeyID, tenantToken("transcribe")), server.Client(), server.URL, nil)

		_, err := e.Transcribe(t.Context(), types.TranscribeRequest{
			Audio: types.Audio{MIME: "audio/wav", Data: make([]byte, 9)},
		})
		if me := transcribeClassErr(t, err); me.Class != types.ClassPermanent {
			t.Errorf("class %d for over-cap inline bytes, want %d", me.Class, types.ClassPermanent)
		}
		if n := cap.count(); n != 0 {
			t.Errorf("%d wire requests for an over-cap refusal, want 0", n)
		}

		reader := &blobReader{blobs: map[string][]byte{"ref-1": make([]byte, 9)}}
		eb := buildTranscriber(t, capped, simpleKeys(transcribeKeyID, tenantToken("transcribe")), server.Client(), server.URL, reader)
		_, err = eb.Transcribe(t.Context(), types.TranscribeRequest{
			Audio: types.Audio{MIME: "audio/wav", Blob: types.Blob{Ref: "ref-1"}},
		})
		if me := transcribeClassErr(t, err); me.Class != types.ClassPermanent {
			t.Errorf("class %d for over-cap resolved bytes, want %d", me.Class, types.ClassPermanent)
		}
		if len(reader.calls) != 1 {
			t.Errorf("reader saw %d calls, want the resolved bytes measured", len(reader.calls))
		}
		if n := cap.count(); n != 0 {
			t.Errorf("%d wire requests for an over-cap blob refusal, want 0", n)
		}

		_, err = e.Transcribe(t.Context(), types.TranscribeRequest{
			Audio: types.Audio{MIME: "audio/wav", Data: make([]byte, 8)},
		})
		if err != nil {
			t.Fatalf("transcribe exactly at the cap: %v", err)
		}
		if n := cap.count(); n != 1 {
			t.Errorf("%d wire requests for an at-cap call, want 1", n)
		}

		raised := transcribeProfile()
		raised.Caps.Speech.MaxAudioBytes = 1 << 30
		er := buildTranscriber(t, raised, simpleKeys(transcribeKeyID, tenantToken("transcribe")), server.Client(), server.URL, nil)
		_, err = er.Transcribe(t.Context(), types.TranscribeRequest{
			Audio: types.Audio{MIME: "audio/wav", Data: make([]byte, int(openai.TranscribeMaxAudioBytes)+1)},
		})
		if me := transcribeClassErr(t, err); me.Class != types.ClassPermanent {
			t.Errorf("class %d with a profile above the default, want %d: the profile never raises the default", me.Class, types.ClassPermanent)
		}
		if n := cap.count(); n != 1 {
			t.Errorf("%d wire requests after the clamped refusal, want 1", n)
		}
	})

	t.Run("model.transcribe-duration-usage", func(t *testing.T) {
		_, server := serveTranscribe(t, func(_ int, _ []byte) (int, http.Header, any) {
			return http.StatusOK, nil, transcribeOK(transcribeServedModel)
		})
		e := buildTranscriber(t, transcribeProfile(), simpleKeys(transcribeKeyID, tenantToken("transcribe")), server.Client(), server.URL, nil)
		resp, err := e.Transcribe(t.Context(), types.TranscribeRequest{
			Audio:    types.Audio{MIME: "audio/wav", Data: []byte("wav-bytes")},
			Language: "de",
			Prompt:   "meeting notes",
		})
		if err != nil {
			t.Fatalf("transcribe with a duration usage block: %v", err)
		}
		if resp.Text != "transcribed text" {
			t.Errorf("text %q, want the provider transcript", resp.Text)
		}
		if resp.Language != "en" {
			t.Errorf("language %q, want the first detected code", resp.Language)
		}
		if resp.Duration != 12*time.Second {
			t.Errorf("duration %s, want 12s", resp.Duration)
		}
		if resp.Usage.AudioSeconds != 12 {
			t.Errorf("audio seconds %v, want the 12 billable seconds", resp.Usage.AudioSeconds)
		}
		if resp.Usage.KeyID != transcribeKeyID {
			t.Errorf("usage key id %q, want %q", resp.Usage.KeyID, transcribeKeyID)
		}
		if resp.Usage.ModelVersion != transcribeServedModel {
			t.Errorf("usage model version %q, want the served %q", resp.Usage.ModelVersion, transcribeServedModel)
		}

		noUsage, noUsageServer := serveTranscribe(t, func(_ int, _ []byte) (int, http.Header, any) {
			return http.StatusOK, nil, map[string]any{
				"text":      "transcribed text",
				"languages": []any{map[string]any{"code": "en"}},
				"model":     transcribeServedModel,
			}
		})
		enu := buildTranscriber(t, transcribeProfile(), simpleKeys(transcribeKeyID, tenantToken("transcribe")), noUsageServer.Client(), noUsageServer.URL, nil)
		resp, err = enu.Transcribe(t.Context(), types.TranscribeRequest{
			Audio: types.Audio{MIME: "audio/wav", Data: []byte("wav-bytes")},
		})
		if err != nil {
			t.Fatalf("transcribe without a usage block: %v", err)
		}
		if resp.Duration != 0 || resp.Usage.AudioSeconds != 0 {
			t.Errorf("duration %s audio seconds %v, want zero without a duration usage block", resp.Duration, resp.Usage.AudioSeconds)
		}
		if resp.Usage.KeyID != transcribeKeyID || resp.Usage.ModelVersion != transcribeServedModel {
			t.Errorf("usage provenance %+v, want key %s model %s", resp.Usage, transcribeKeyID, transcribeServedModel)
		}

		form := parseTranscribeForm(t, noUsage, 0)
		if _, ok := form.Value["languages"]; ok {
			t.Errorf("sent body carries languages for an empty hint")
		}
		if _, ok := form.Value["prompt"]; ok {
			t.Errorf("sent body carries prompt for an empty prompt")
		}
	})

	t.Run("model.transcribe-tenant-key", func(t *testing.T) {
		cap, server := serveTranscribe(t, func(_ int, _ []byte) (int, http.Header, any) {
			return http.StatusOK, nil, transcribeOK(transcribeDeclaredModel)
		})
		tenantProfile := transcribeProfile()
		tenantProfile.Keys = types.TenantKey

		keys := &keySource{id: transcribeKeyID, token: tenantToken("platform")}
		e := buildTranscriber(t, tenantProfile, keys, server.Client(), server.URL, nil)

		_, err := e.Transcribe(t.Context(), types.TranscribeRequest{
			Audio: types.Audio{MIME: "audio/wav", Data: []byte("wav-bytes")},
		})
		if me := transcribeClassErr(t, err); me.Class != types.ClassPermanent {
			t.Errorf("class %d without a principal, want %d", me.Class, types.ClassPermanent)
		}
		if len(keys.calls) != 0 {
			t.Errorf("key source saw %d lookups without a principal, want 0: the platform credential is never consulted", len(keys.calls))
		}
		if n := cap.count(); n != 0 {
			t.Errorf("%d wire requests for a refusal before transport, want 0", n)
		}

		ctx := types.WithPrincipal(t.Context(), types.Principal{Subject: "u1"})
		_, err = e.Transcribe(ctx, types.TranscribeRequest{
			Audio: types.Audio{MIME: "audio/wav", Data: []byte("wav-bytes")},
		})
		if me := transcribeClassErr(t, err); me.Class != types.ClassPermanent {
			t.Errorf("class %d with an empty tenant, want %d", me.Class, types.ClassPermanent)
		}
		if len(keys.calls) != 0 {
			t.Errorf("key source saw %d lookups with an empty tenant, want 0", len(keys.calls))
		}

		tenantKeys := &keySource{
			byTenant: map[string]types.ProviderCredential{
				"tenant-a": {ID: "tenant-key-a", Token: tenantToken("a")},
			},
		}
		te := buildTranscriber(t, tenantProfile, tenantKeys, server.Client(), server.URL, nil)
		tctx := types.WithPrincipal(t.Context(), types.Principal{Subject: "u1", Tenant: "tenant-a"})
		resp, err := te.Transcribe(tctx, types.TranscribeRequest{
			Audio: types.Audio{MIME: "audio/wav", Data: []byte("wav-bytes")},
		})
		if err != nil {
			t.Fatalf("transcribe with a tenant key: %v", err)
		}
		if resp.Usage.KeyID != "tenant-key-a" {
			t.Errorf("usage key id %q, want the tenant credential", resp.Usage.KeyID)
		}
		if len(tenantKeys.calls) != 1 || tenantKeys.calls[0].tenant != "tenant-a" {
			t.Errorf("key source saw %+v, want exactly the tenant lookup", tenantKeys.calls)
		}
		_, header := cap.request(0)
		if auth := header.Get("Authorization"); auth != "Bearer "+tenantToken("a") {
			t.Errorf("authorization %q, want the tenant credential on the wire", auth)
		}

		fallbackKeys := &keySource{
			id:    transcribeKeyID,
			token: tenantToken("platform"),
			errs:  map[string]error{"tenant-b": types.ErrNoProviderKey},
		}
		fe := buildTranscriber(t, func() types.ModelProfile {
			p := transcribeProfile()
			p.Keys = types.TenantOrPlatformKey
			return p
		}(), fallbackKeys, server.Client(), server.URL, nil)
		fctx := types.WithPrincipal(t.Context(), types.Principal{Subject: "u1", Tenant: "tenant-b"})
		resp, err = fe.Transcribe(fctx, types.TranscribeRequest{
			Audio: types.Audio{MIME: "audio/wav", Data: []byte("wav-bytes")},
		})
		if err != nil {
			t.Fatalf("transcribe with the platform fallback: %v", err)
		}
		if resp.Usage.KeyID != transcribeKeyID {
			t.Errorf("usage key id %q, want the platform fallback credential", resp.Usage.KeyID)
		}
		if len(fallbackKeys.calls) != 2 || fallbackKeys.calls[0].tenant != "tenant-b" || fallbackKeys.calls[1].tenant != "" {
			t.Errorf("key source saw %+v, want the tenant lookup then the empty-tenant fallback", fallbackKeys.calls)
		}

		platformKeys := &keySource{id: transcribeKeyID, token: tenantToken("platform")}
		pe := buildTranscriber(t, transcribeProfile(), platformKeys, server.Client(), server.URL, nil)
		resp, err = pe.Transcribe(fctx, types.TranscribeRequest{
			Audio: types.Audio{MIME: "audio/wav", Data: []byte("wav-bytes")},
		})
		if err != nil {
			t.Fatalf("transcribe under the platform key mode: %v", err)
		}
		if len(platformKeys.calls) != 1 || platformKeys.calls[0].tenant != "" {
			t.Errorf("key source saw %+v, want exactly the empty-tenant platform lookup", platformKeys.calls)
		}
	})

	t.Run("model.transcribe-version-evidence", func(t *testing.T) {
		cap, server := serveTranscribe(t, func(_ int, _ []byte) (int, http.Header, any) {
			return http.StatusOK, nil, map[string]any{
				"text":      "transcribed text",
				"languages": []any{map[string]any{"code": "en"}},
				"usage":     map[string]any{"type": "duration", "seconds": 12},
			}
		})
		e := buildTranscriber(t, transcribeProfile(), simpleKeys(transcribeKeyID, tenantToken("transcribe")), server.Client(), server.URL, nil)
		resp, err := e.Transcribe(t.Context(), types.TranscribeRequest{
			Audio: types.Audio{MIME: "audio/wav", Data: []byte("wav-bytes")},
		})
		if err != nil {
			t.Fatalf("transcribe without a reported model: %v", err)
		}
		if resp.Usage.ModelVersion != "" {
			t.Errorf("usage model version %q, want empty: the requested alias %q is never recorded as served", resp.Usage.ModelVersion, transcribeDeclaredModel)
		}

		strict := transcribeProfile()
		strict.Caps.StrictVersion = true
		es := buildTranscriber(t, strict, simpleKeys(transcribeKeyID, tenantToken("transcribe")), server.Client(), server.URL, nil)
		_, err = es.Transcribe(t.Context(), types.TranscribeRequest{
			Audio: types.Audio{MIME: "audio/wav", Data: []byte("wav-bytes")},
		})
		if me := transcribeClassErr(t, err); me.Class != types.ClassVersionDrift {
			t.Errorf("class %d for an unverified version on a strict profile, want %d", me.Class, types.ClassVersionDrift)
		}

		_, changedServer := serveTranscribe(t, func(_ int, _ []byte) (int, http.Header, any) {
			return http.StatusOK, nil, transcribeOK("other-transcribe")
		})
		ec := buildTranscriber(t, strict, simpleKeys(transcribeKeyID, tenantToken("transcribe")), changedServer.Client(), changedServer.URL, nil)
		_, err = ec.Transcribe(t.Context(), types.TranscribeRequest{
			Audio: types.Audio{MIME: "audio/wav", Data: []byte("wav-bytes")},
		})
		if me := transcribeClassErr(t, err); me.Class != types.ClassVersionDrift {
			t.Errorf("class %d for a differing version on a strict profile, want %d", me.Class, types.ClassVersionDrift)
		}
		if n := cap.count(); n != 2 {
			t.Errorf("%d wire requests, want 2: both strict calls reached the provider once", n)
		}
	})

	t.Run("model.transcribe-openai-wire", func(t *testing.T) {
		cap, server := serveTranscribe(t, func(_ int, _ []byte) (int, http.Header, any) {
			return http.StatusOK, nil, transcribeOK(transcribeDeclaredModel)
		})
		e := buildTranscriber(t, transcribeProfile(), simpleKeys(transcribeKeyID, tenantToken("transcribe")), server.Client(), server.URL, nil)
		req := types.TranscribeRequest{
			Audio:    types.Audio{MIME: "audio/wav", Data: []byte("wav-bytes")},
			Language: "de",
			Prompt:   "meeting notes",
			Metadata: types.RequestMetadata{CostTags: types.CostTags{
				Feature:     "wire-tag-feature",
				Environment: "wire-tag-env",
				CostCenter:  "wire-tag-cc",
			}},
		}
		if _, err := e.Transcribe(t.Context(), req); err != nil {
			t.Fatalf("transcribe with a hint and a prompt: %v", err)
		}
		if n := cap.count(); n != 1 {
			t.Fatalf("%d wire requests, want 1", n)
		}
		body, _ := cap.request(0)
		form := parseTranscribeForm(t, cap, 0)
		if got, ok := form.Value["model"]; !ok || len(got) != 1 || got[0] != transcribeDeclaredModel {
			t.Errorf("model field %v, want the declared model", form.Value["model"])
		}
		if got, ok := form.Value["languages"]; !ok || len(got) != 1 || got[0] != `["de"]` {
			t.Errorf("languages field %v, want the hint as the documented array", form.Value["languages"])
		}
		if got, ok := form.Value["prompt"]; !ok || len(got) != 1 || got[0] != "meeting notes" {
			t.Errorf("prompt field %v, want the prompt unchanged", form.Value["prompt"])
		}
		parts := form.File["file"]
		if len(parts) != 1 {
			t.Fatalf("%d file parts, want the audio on one file part", len(parts))
		}
		if !strings.HasSuffix(parts[0].Filename, ".wav") {
			t.Errorf("filename %q, want the documented input format as extension", parts[0].Filename)
		}
		if ct := parts[0].Header.Get("Content-Type"); ct != "audio/wav" {
			t.Errorf("file part content type %q, want the audio MIME", ct)
		}
		fh, err := parts[0].Open()
		if err != nil {
			t.Fatalf("open file part: %v", err)
		}
		sent, err := io.ReadAll(fh)
		_ = fh.Close()
		if err != nil {
			t.Fatalf("read file part: %v", err)
		}
		if !bytes.Equal(sent, []byte("wav-bytes")) {
			t.Errorf("file part carries %q, want the inline bytes", sent)
		}
		if _, ok := form.Value["response_format"]; ok {
			t.Errorf("sent body carries response_format, want the documented default only")
		}
		if sent := string(body); strings.Contains(sent, "wire-tag-") {
			t.Errorf("sent body carries cost tag values: %s", sent)
		}

		empty, emptyServer := serveTranscribe(t, func(_ int, _ []byte) (int, http.Header, any) {
			return http.StatusOK, nil, transcribeOK(transcribeDeclaredModel)
		})
		ee := buildTranscriber(t, transcribeProfile(), simpleKeys(transcribeKeyID, tenantToken("transcribe")), emptyServer.Client(), emptyServer.URL, nil)
		if _, err := ee.Transcribe(t.Context(), types.TranscribeRequest{
			Audio: types.Audio{MIME: "audio/mp4", Data: []byte("m4a-bytes")},
		}); err != nil {
			t.Fatalf("transcribe without a hint: %v", err)
		}
		eform := parseTranscribeForm(t, empty, 0)
		if _, ok := eform.Value["languages"]; ok {
			t.Errorf("sent body carries languages for an empty hint")
		}
		if _, ok := eform.Value["prompt"]; ok {
			t.Errorf("sent body carries prompt for an empty prompt")
		}
		eparts := eform.File["file"]
		if len(eparts) != 1 || !strings.HasSuffix(eparts[0].Filename, ".m4a") || eparts[0].Header.Get("Content-Type") != "audio/mp4" {
			t.Errorf("file part %+v, want the m4a mapping for audio/mp4", eparts)
		}

		var targetHits sync.Mutex
		targetCount := 0
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			targetHits.Lock()
			targetCount++
			targetHits.Unlock()
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(target.Close)

		token := tenantToken("redir")
		source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", target.URL+"/collect?t="+token)
			w.WriteHeader(http.StatusFound)
		}))
		t.Cleanup(source.Close)

		ered := buildTranscriber(t, transcribeProfile(), simpleKeys(transcribeKeyID, token), source.Client(), source.URL, nil)
		_, err = ered.Transcribe(t.Context(), types.TranscribeRequest{
			Audio: types.Audio{MIME: "audio/wav", Data: []byte("wav-bytes")},
		})
		if me := transcribeClassErr(t, err); me.Status != http.StatusFound || me.Class != types.ClassPermanent {
			t.Errorf("status %d class %d, want the 302 verdict reported as permanent", me.Status, me.Class)
		}
		targetHits.Lock()
		hits := targetCount
		targetHits.Unlock()
		if hits != 0 {
			t.Errorf("redirect target received %d requests, want 0", hits)
		}
	})

	t.Run("model.transcribe-openai-error-classes", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			status int
			header http.Header
			code   string
			class  types.ErrorClass
			retry  time.Duration
		}{
			{"rate limited", http.StatusTooManyRequests, http.Header{"Retry-After": []string{"7"}}, "", types.ClassRateLimited, 7 * time.Second},
			{"transient", http.StatusInternalServerError, nil, "", types.ClassTransient, 0},
			{"auth", http.StatusUnauthorized, nil, "", types.ClassAuth, 0},
			{"permanent", http.StatusBadRequest, nil, "", types.ClassPermanent, 0},
			{"context overflow", http.StatusBadRequest, nil, "context_length_exceeded", types.ClassContextOverflow, 0},
			{"retired model", http.StatusNotFound, nil, "model_not_found", types.ClassDeprecated, 0},
		} {
			t.Run(tc.name, func(t *testing.T) {
				cap, server := serveTranscribe(t, func(_ int, _ []byte) (int, http.Header, any) {
					return tc.status, tc.header, transcribeErrBody("provider refused", tc.code)
				})
				e := buildTranscriber(t, transcribeProfile(), simpleKeys(transcribeKeyID, tenantToken("transcribe")), server.Client(), server.URL, nil)
				_, err := e.Transcribe(t.Context(), types.TranscribeRequest{
					Audio: types.Audio{MIME: "audio/wav", Data: []byte("wav-bytes")},
				})
				me := transcribeClassErr(t, err)
				if me.Class != tc.class {
					t.Errorf("class %d, want %d", me.Class, tc.class)
				}
				if me.RetryAfter != tc.retry {
					t.Errorf("RetryAfter %s, want exactly %s", me.RetryAfter, tc.retry)
				}
				if n := cap.count(); n != 1 {
					t.Errorf("%d wire requests, want 1: the adapter never retries", n)
				}
			})
		}

		var targetHits sync.Mutex
		targetCount := 0
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			targetHits.Lock()
			targetCount++
			targetHits.Unlock()
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(target.Close)

		token := tenantToken("echo")
		source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", target.URL+"/collect?t="+token)
			w.WriteHeader(http.StatusFound)
			// The redirect target was never chosen by the configuration;
			// the body echoes the credential it received.
			_, _ = io.WriteString(w, "moved: "+token)
		}))
		t.Cleanup(source.Close)

		var logs captureHandler
		withSlog(t, &logs)
		ered := buildTranscriber(t, transcribeProfile(), simpleKeys(transcribeKeyID, token), source.Client(), source.URL, nil)
		_, err := ered.Transcribe(t.Context(), types.TranscribeRequest{
			Audio: types.Audio{MIME: "audio/wav", Data: []byte("wav-bytes")},
		})
		if me := transcribeClassErr(t, err); me.Status != http.StatusFound || me.Class != types.ClassPermanent {
			t.Fatalf("status %d class %d, want the 302 verdict reported as permanent", me.Status, me.Class)
		}
		targetHits.Lock()
		hits := targetCount
		targetHits.Unlock()
		if hits != 0 {
			t.Errorf("redirect target received %d requests, want 0", hits)
		}
		if strings.Contains(err.Error(), token) {
			t.Errorf("error carries the credential: %v", err)
		}
		for _, value := range logs.attrValues() {
			if strings.Contains(value, token) {
				t.Errorf("captured log attribute carries the credential: %q", value)
			}
		}
		for _, rec := range logs.records {
			if strings.Contains(rec.Message, token) {
				t.Errorf("captured log message carries the credential: %q", rec.Message)
			}
		}
	})

	t.Run("model.transcribe-openai-construction", func(t *testing.T) {
		reader := &blobReader{blobs: map[string][]byte{"ref-1": []byte("wav-bytes")}}
		cap, server := serveTranscribe(t, func(_ int, _ []byte) (int, http.Header, any) {
			return http.StatusOK, nil, transcribeOK(transcribeDeclaredModel)
		})
		e := buildTranscriber(t, transcribeProfile(), simpleKeys(transcribeKeyID, tenantToken("transcribe")), server.Client(), server.URL, reader)
		resp, err := e.Transcribe(t.Context(), types.TranscribeRequest{
			Audio: types.Audio{MIME: "audio/wav", Blob: types.Blob{Ref: "ref-1"}},
		})
		if err != nil {
			t.Fatalf("transcribe on a profile without streaming or fidelity: %v", err)
		}
		if resp.Text != "transcribed text" {
			t.Errorf("text %q, want the provider transcript", resp.Text)
		}
		if !slices.Equal(reader.calls, []string{"ref-1"}) {
			t.Errorf("reader saw %v, want the injected blob reader consulted", reader.calls)
		}
		if n := cap.count(); n != 1 {
			t.Errorf("%d wire requests, want 1", n)
		}

		_, err = openai.New(openai.Config{
			Profile:   transcribeProfile(),
			Endpoint:  server.URL,
			Transport: server.Client(),
			Keys:      simpleKeys(transcribeKeyID, tenantToken("transcribe")),
		})
		if err == nil || !strings.Contains(err.Error(), "does not declare streaming") {
			t.Errorf("chat construction error %v, want the streaming refusal unchanged", err)
		}
	})
}
