package attemptkey

import (
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/internal/compat"
	"github.com/victorzhuk/gohan/std"               // want: denied root-internal-core-only
	"github.com/victorzhuk/gohan/std/limit"         // want: denied root-internal-core-only
	"github.com/victorzhuk/gohan/testkit/gohantest" // want: denied root-internal-core-only

	"example.com/thirdparty/p"                   // want: denied root-internal-core-only
	"github.com/victorzhuk/gohan/adapter/openai" // want: denied root-internal-core-only
)

var _ = gohan.Name
var _ = types.Name
var _ = compat.Name
var _ = std.Name
var _ = limit.Name
var _ = gohantest.Name
var _ = openai.Name
var _ = p.Name
