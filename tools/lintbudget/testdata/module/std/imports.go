package std

import (
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/internal/compat"
	"github.com/victorzhuk/gohan/std/limit"

	"github.com/victorzhuk/gohan/adapter/openai" // want: denied std-no-adapter
)

var _ = gohan.Name
var _ = types.Name
var _ = compat.Name
var _ = limit.Name
var _ = openai.Name
