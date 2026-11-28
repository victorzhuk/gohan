package attemptkey

import (
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/internal/compat"
	"github.com/victorzhuk/gohan/std"
	"github.com/victorzhuk/gohan/std/limit"
	"github.com/victorzhuk/gohan/testkit/gohantest"

	"example.com/thirdparty/p"                   // want: denied root-stdlib-only
	"github.com/victorzhuk/gohan/adapter/openai" // want: denied root-stdlib-only
)

var _ = gohan.Name
var _ = types.Name
var _ = compat.Name
var _ = std.Name
var _ = limit.Name
var _ = gohantest.Name
var _ = openai.Name
var _ = p.Name
