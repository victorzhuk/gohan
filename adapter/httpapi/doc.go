// Package httpapi hosts the gohan HTTP transport.
//
// The server is generated from api/gohan.yaml; handlers only translate
// between wire types and core calls. A host may wrap the handler to bind
// the approval expirer before takeover with a token.
package httpapi
