package gohan

import (
	"fmt"

	"github.com/victorzhuk/gohan/adapter/openai" // want: denied core-no-std-or-adapter
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/corex" // want: denied core-no-std-or-adapter
	"github.com/victorzhuk/gohan/internal/compat"
	"github.com/victorzhuk/gohan/std/limit"         // want: denied core-no-std-or-adapter
	"github.com/victorzhuk/gohan/testkit/gohantest" // want: denied core-no-std-or-adapter
)

var _ = fmt.Sprint
var _ = openai.Name
var _ = stores.Name
var _ = corex.Name
var _ = compat.Name
var _ = limit.Name
var _ = gohantest.Name
