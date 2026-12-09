package types

import "context"

// Embedder is the optional adapter port that embeds texts with the
// provider serving the returned profile. Core declares the slot only: an
// adapter that exposes an embeddings endpoint implements it, and assembly
// wires it beside the chat port.
type Embedder interface {
	Profile() ModelProfile
	Embed(ctx context.Context, req EmbedRequest) (EmbedResponse, error)
}

// EmbedRequest carries the texts to embed. Dimensions pins the vector
// width; zero means the provider default. Metadata carries the run
// attributes the provider may map onto the request, the same record the
// chat path forwards.
type EmbedRequest struct {
	Texts      []string
	Dimensions int
	Metadata   RequestMetadata
}

// EmbedResponse returns one vector per input text, in request order, plus
// the usage the provider reported for the call.
type EmbedResponse struct {
	Vectors []Embedding
	Usage   EmbedUsage
}

// Embedding is one embedded text. Dimensions always equals len(Vector);
// ModelVersion is the identifier of the model that served the vector,
// never the profile alias.
type Embedding struct {
	Vector       []float32
	ModelVersion string
	Dimensions   int
}

// EmbedUsage records the input tokens the embed call consumed. KeyID
// identifies the credential that served the call and drops from every
// record that leaves the ledger. ModelVersion is the served model
// identifier, not the profile alias. Estimated marks tokens the caller
// counted locally because the provider reported none.
type EmbedUsage struct {
	InputTokens  int
	KeyID        string
	ModelVersion string
	Estimated    bool
}
