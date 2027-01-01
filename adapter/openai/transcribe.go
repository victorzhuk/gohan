package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"slices"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// Transcription support and limits are adapter-declared policy: the
// transcriptions endpoint serves gpt-transcribe only and takes at most
// 25 MiB per file. A profile may lower the byte bound, never raise it.
const (
	TranscribeMaxAudioBytes      = int64(25 << 20)
	transcribeModel              = "gpt-transcribe"
	maxTranscribeResponseBytes   = 1 << 20
	maxTranscribeDurationSeconds = 9_223_372_036 // largest whole seconds that fit time.Duration
)

// transcribeModels lists the transcription models this adapter serves; a
// profile naming another model fails before any transport call.
var transcribeModels = []string{transcribeModel}

// transcribeMIMEs maps the audio MIME types the transcription endpoint
// documents onto the filename extension each input format needs.
var transcribeMIMEs = map[string]string{
	"audio/flac":      "flac",
	"audio/x-flac":    "flac",
	"audio/mpeg":      "mp3",
	"audio/mp3":       "mp3",
	"audio/mpga":      "mpga",
	"audio/mp4":       "m4a",
	"audio/x-m4a":     "m4a",
	"video/mp4":       "mp4",
	"video/mpeg":      "mpeg",
	"audio/ogg":       "ogg",
	"application/ogg": "ogg",
	"audio/wav":       "wav",
	"audio/wave":      "wav",
	"audio/x-wav":     "wav",
	"audio/webm":      "webm",
	"video/webm":      "webm",
}

// BlobReader reads one stored blob's bytes: the OutputStore.Get shape
// services already hold. A transcriber built without one refuses a blob
// reference before any transport call.
type BlobReader interface {
	Get(ctx context.Context, ref string) ([]byte, error)
}

// TranscribeConfig builds a ProviderTranscriber. The profile carries the
// capability decisions; the endpoint, key source and blob reader carry the
// deployment specifics.
type TranscribeConfig struct {
	Profile   types.ModelProfile
	Endpoint  string
	Transport Transport
	Keys      types.ProviderKeySource
	Blobs     BlobReader
	Now       func() time.Time
}

// ProviderTranscriber transcribes audio with the /audio/transcriptions
// primitive over the same endpoint and credential seam the Provider uses.
// It is unary: the call answers one whole transcript.
type ProviderTranscriber struct {
	profile   types.ModelProfile
	endpoint  string
	transport Transport
	keys      types.ProviderKeySource
	blobs     BlobReader
	now       func() time.Time
}

var _ types.Transcriber = (*ProviderTranscriber)(nil)

// NewTranscriber pins the transcriber to the provider configuration. Only
// the profile name and the key source are required: a transcription
// endpoint serves a profile that streams nothing.
func NewTranscriber(cfg TranscribeConfig) (*ProviderTranscriber, error) {
	p := cfg.Profile
	if p.Name == "" {
		return nil, fmt.Errorf("profile %q: transcription needs a profile name", p.Name)
	}
	if cfg.Keys == nil {
		return nil, fmt.Errorf("profile %q has no provider key source", p.Name)
	}
	endpoint := cfg.Endpoint
	if endpoint == "" {
		endpoint = defaultEndpoint
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &ProviderTranscriber{
		profile:   p,
		endpoint:  endpoint,
		transport: refusingTransport(cfg.Transport),
		keys:      cfg.Keys,
		blobs:     cfg.Blobs,
		now:       now,
	}, nil
}

// Profile reports the profile the transcriber was built with.
func (t *ProviderTranscriber) Profile() types.ModelProfile { return t.profile }

// Transcribe sends the request's audio once. Validation runs before the
// transport; a refused or failing call sends nothing.
func (t *ProviderTranscriber) Transcribe(ctx context.Context, req types.TranscribeRequest) (types.Transcript, error) {
	if err := ctx.Err(); err != nil {
		return types.Transcript{}, context.Cause(ctx)
	}
	if req.Audio.URL != "" {
		return types.Transcript{}, t.refuse(types.ClassPermanent, "gohan.transcribe_url",
			"transcription takes inline data or a blob ref; a URL is never fetched")
	}
	hasData := len(req.Audio.Data) > 0
	hasRef := req.Audio.Blob.Ref != ""
	if hasData == hasRef {
		return types.Transcript{}, t.refuse(types.ClassPermanent, "gohan.transcribe_audio_source",
			"audio carries exactly one source: inline data or a blob ref")
	}
	if !slices.Contains(transcribeModels, t.profile.Version) {
		return types.Transcript{}, t.refuse(types.ClassPermanent, "gohan.transcribe_model_unsupported",
			fmt.Sprintf("profile %q names model %q, which the transcription endpoint does not serve", t.profile.Name, t.profile.Version))
	}
	ext, ok := transcribeMIMEs[req.Audio.MIME]
	if !ok {
		return types.Transcript{}, t.refuse(types.ClassPermanent, "gohan.transcribe_mime_unsupported",
			fmt.Sprintf("audio MIME %q is outside the transcription endpoint's input formats", req.Audio.MIME))
	}
	audio := req.Audio.Data
	if hasRef {
		if t.blobs == nil {
			return types.Transcript{}, t.refuse(types.ClassPermanent, "gohan.transcribe_reader_missing",
				fmt.Sprintf("blob ref %q arrives with no configured blob reader", req.Audio.Blob.Ref))
		}
		resolved, err := t.blobs.Get(ctx, req.Audio.Blob.Ref)
		if ctx.Err() != nil {
			return types.Transcript{}, context.Cause(ctx)
		}
		if err != nil {
			return types.Transcript{}, &types.ModelError{
				Class:    types.ClassTransient,
				Provider: t.profile.Name,
				Code:     "gohan.transcribe_blob_read",
				Err:      fmt.Errorf("read blob %q: %w", req.Audio.Blob.Ref, err),
			}
		}
		audio = resolved
	}
	if n := int64(len(audio)); n > t.audioCap() {
		return types.Transcript{}, t.refuse(types.ClassPermanent, "gohan.transcribe_audio_cap",
			fmt.Sprintf("audio carries %d bytes, above the %d-byte cap", n, t.audioCap()))
	}
	cred, err := t.resolveKey(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return types.Transcript{}, context.Cause(ctx)
		}
		return types.Transcript{}, &types.ModelError{
			Class:    types.ClassPermanent,
			Provider: t.profile.Name,
			Code:     "gohan.transcribe_key_unresolved",
			Err:      err,
		}
	}
	return t.post(ctx, cred, req, ext, audio)
}

// audioCap resolves the effective input bound: the profile value when the
// profile lowers it, the declared default otherwise.
func (t *ProviderTranscriber) audioCap() int64 {
	if p := t.profile.Caps.Speech.MaxAudioBytes; p > 0 && p < TranscribeMaxAudioBytes {
		return p
	}
	return TranscribeMaxAudioBytes
}

func (t *ProviderTranscriber) refuse(class types.ErrorClass, code, message string) *types.ModelError {
	return &types.ModelError{
		Class:    class,
		Provider: t.profile.Name,
		Code:     code,
		Err:      errors.New(message),
	}
}

// resolveKey resolves the credential for one transcription call. TenantKey
// fails closed before any lookup when the context carries no tenant; under
// TenantOrPlatformKey only a missing tenant key falls back to the platform
// credential.
func (t *ProviderTranscriber) resolveKey(ctx context.Context) (types.ProviderCredential, error) {
	tenant := ""
	if principal, ok := types.PrincipalFrom(ctx); ok {
		tenant = principal.Tenant
	}
	switch t.profile.Keys {
	case types.TenantKey:
		if tenant == "" {
			return types.ProviderCredential{}, fmt.Errorf("profile %q requires a tenant principal with a provider key", t.profile.Name)
		}
		return t.credential(ctx, tenant)
	case types.TenantOrPlatformKey:
		if tenant != "" {
			cred, err := t.keys.ProviderKey(ctx, t.profile.Name, tenant)
			if err == nil {
				return t.validated(ctx, cred)
			}
			if !errors.Is(err, types.ErrNoProviderKey) {
				return types.ProviderCredential{}, fmt.Errorf("resolve provider key: %w", err)
			}
		}
	}
	return t.credential(ctx, "")
}

func (t *ProviderTranscriber) credential(ctx context.Context, tenant string) (types.ProviderCredential, error) {
	cred, err := t.keys.ProviderKey(ctx, t.profile.Name, tenant)
	if err != nil {
		return types.ProviderCredential{}, fmt.Errorf("resolve provider key: %w", err)
	}
	return t.validated(ctx, cred)
}

func (t *ProviderTranscriber) validated(ctx context.Context, cred types.ProviderCredential) (types.ProviderCredential, error) {
	if v, ok := t.keys.(types.ProviderKeyValidator); ok {
		if err := v.Validate(ctx, t.profile.Name, cred); err != nil {
			return types.ProviderCredential{}, fmt.Errorf("validate provider key: %w", err)
		}
	}
	return cred, nil
}

// post sends one transcription. The profile's FirstChunk timeout bounds the
// wait for the response; the caller's earlier deadline wins.
func (t *ProviderTranscriber) post(ctx context.Context, cred types.ProviderCredential, req types.TranscribeRequest, ext string, audio []byte) (types.Transcript, error) {
	callCtx := ctx
	if d := t.profile.Timeout.FirstChunk; d > 0 {
		var cancel context.CancelFunc
		callCtx, cancel = context.WithTimeout(ctx, d)
		defer cancel()
	}
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, err := writer.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {fmt.Sprintf(`form-data; name="file"; filename="audio.%s"`, ext)},
		"Content-Type":        {req.Audio.MIME},
	})
	if err != nil {
		return types.Transcript{}, &types.ModelError{
			Class:    types.ClassPermanent,
			Provider: t.profile.Name,
			Err:      fmt.Errorf("encode request: %w", err),
		}
	}
	if _, err := part.Write(audio); err != nil {
		return types.Transcript{}, &types.ModelError{
			Class:    types.ClassPermanent,
			Provider: t.profile.Name,
			Err:      fmt.Errorf("encode request: %w", err),
		}
	}
	if err := writer.WriteField("model", t.profile.Version); err != nil {
		return types.Transcript{}, &types.ModelError{
			Class:    types.ClassPermanent,
			Provider: t.profile.Name,
			Err:      fmt.Errorf("encode request: %w", err),
		}
	}
	if req.Language != "" {
		languages, err := json.Marshal([]string{req.Language})
		if err != nil {
			return types.Transcript{}, &types.ModelError{
				Class:    types.ClassPermanent,
				Provider: t.profile.Name,
				Err:      fmt.Errorf("encode request: %w", err),
			}
		}
		if err := writer.WriteField("languages", string(languages)); err != nil {
			return types.Transcript{}, &types.ModelError{
				Class:    types.ClassPermanent,
				Provider: t.profile.Name,
				Err:      fmt.Errorf("encode request: %w", err),
			}
		}
	}
	if req.Prompt != "" {
		if err := writer.WriteField("prompt", req.Prompt); err != nil {
			return types.Transcript{}, &types.ModelError{
				Class:    types.ClassPermanent,
				Provider: t.profile.Name,
				Err:      fmt.Errorf("encode request: %w", err),
			}
		}
	}
	if err := writer.Close(); err != nil {
		return types.Transcript{}, &types.ModelError{
			Class:    types.ClassPermanent,
			Provider: t.profile.Name,
			Err:      fmt.Errorf("encode request: %w", err),
		}
	}
	hreq, err := http.NewRequestWithContext(callCtx, http.MethodPost, t.endpoint+"/audio/transcriptions", body)
	if err != nil {
		return types.Transcript{}, &types.ModelError{
			Class:    types.ClassPermanent,
			Provider: t.profile.Name,
			Err:      fmt.Errorf("build request: %w", err),
		}
	}
	hreq.Header.Set("Content-Type", writer.FormDataContentType())
	hreq.Header.Set("Authorization", "Bearer "+cred.Token)
	resp, err := t.transport.Do(hreq)
	if err != nil {
		if ctx.Err() != nil {
			return types.Transcript{}, context.Cause(ctx)
		}
		return types.Transcript{}, &types.ModelError{
			Class:    types.ClassTransient,
			Provider: t.profile.Name,
			Err:      errors.New("send request: " + redactToken(cred.Token, err.Error())),
		}
	}
	defer func() { _ = resp.Body.Close() }()
	if ctx.Err() != nil {
		return types.Transcript{}, context.Cause(ctx)
	}
	if resp.StatusCode/100 != 2 {
		mapped := classifyResponseError(t.profile.Name, cred.Token, t.now, resp)
		if ctx.Err() != nil {
			return types.Transcript{}, context.Cause(ctx)
		}
		return types.Transcript{}, mapped
	}
	payload, err := io.ReadAll(io.LimitReader(resp.Body, maxTranscribeResponseBytes+1))
	if ctx.Err() != nil {
		return types.Transcript{}, context.Cause(ctx)
	}
	if err != nil {
		return types.Transcript{}, &types.ModelError{
			Class:    types.ClassTransient,
			Provider: t.profile.Name,
			Err:      fmt.Errorf("read response: %w", err),
		}
	}
	if len(payload) > maxTranscribeResponseBytes {
		return types.Transcript{}, t.refuse(types.ClassPermanent, "gohan.transcribe_response_cap",
			fmt.Sprintf("transcription response exceeds %d bytes", maxTranscribeResponseBytes))
	}
	var wire wireTranscribeResponse
	if err := json.Unmarshal(payload, &wire); err != nil {
		return types.Transcript{}, &types.ModelError{
			Class:    types.ClassPermanent,
			Provider: t.profile.Name,
			Err:      fmt.Errorf("decode response: %w", err),
		}
	}
	if wire.Text == nil {
		return types.Transcript{}, t.refuse(types.ClassPermanent, "gohan.transcribe_field_missing",
			"transcription response carries no text field")
	}
	served := wire.Model
	if t.profile.Caps.StrictVersion && (served == "" || served != t.profile.Version) {
		return types.Transcript{}, &types.ModelError{
			Class:    types.ClassVersionDrift,
			Provider: t.profile.Name,
			Err: fmt.Errorf("served model version %q drifts from pinned profile version %q",
				served, t.profile.Version),
		}
	}
	transcript := types.Transcript{Text: *wire.Text, Usage: types.SpeechUsage{KeyID: cred.ID}}
	for _, language := range wire.Languages {
		transcript.Language = language.Code
		break
	}
	switch {
	case wire.Usage == nil:
	case wire.Usage.Type == "duration":
		seconds := wire.Usage.Seconds
		if math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds < 0 || seconds > maxTranscribeDurationSeconds {
			return types.Transcript{}, t.refuse(types.ClassPermanent, "gohan.transcribe_usage_duration",
				fmt.Sprintf("transcription reports invalid duration %v seconds", seconds))
		}
		transcript.Duration = time.Duration(seconds * float64(time.Second))
		transcript.Usage.AudioSeconds = seconds
	case wire.Usage.Type == "tokens":
		return types.Transcript{}, t.refuse(types.ClassPermanent, "gohan.transcribe_usage_unit",
			"transcription bills audio seconds; the response reports token usage")
	default:
		return types.Transcript{}, t.refuse(types.ClassPermanent, "gohan.transcribe_usage_unit",
			fmt.Sprintf("transcription reports unknown usage type %q", wire.Usage.Type))
	}
	transcript.Usage.ModelVersion = served
	return transcript, nil
}

type wireTranscribeResponse struct {
	Text      *string              `json:"text"`
	Languages []wireTranscribeCode `json:"languages"`
	Usage     *wireTranscribeUsage `json:"usage"`
	Model     string               `json:"model"`
}

type wireTranscribeCode struct {
	Code string `json:"code"`
}

type wireTranscribeUsage struct {
	Type    string  `json:"type"`
	Seconds float64 `json:"seconds"`
}
