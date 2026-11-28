package types

import (
	"context"

	gohan "github.com/victorzhuk/gohan/core"   // want: denied types-floor, core-leaf-no-driver-or-runtime
	"github.com/victorzhuk/gohan/core/runtime" // want: denied types-floor, core-leaf-no-driver-or-runtime
)

var _ = context.Background
var _ = gohan.Name
var _ = runtime.Name
