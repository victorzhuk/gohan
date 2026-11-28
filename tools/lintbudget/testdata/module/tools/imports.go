package tools

import (
	"github.com/victorzhuk/gohan/core/types"

	"example.com/thirdparty/p"                   // want: denied root-stdlib-only
	"github.com/victorzhuk/gohan/adapter/openai" // want: denied root-stdlib-only
)

var _ = types.Name
var _ = openai.Name
var _ = p.Name
