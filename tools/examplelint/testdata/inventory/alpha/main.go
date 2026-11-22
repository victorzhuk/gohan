package alpha

import (
	"fmt"

	"github.com/victorzhuk/gohan/examples/alpha/sub"
)

const Title = "alpha"

func Hello() string {
	return fmt.Sprintf("%s/%s", Title, sub.Name)
}
