// Command migrate applies and inspects embedded NeoPush PostgreSQL schema migrations.
package main

import (
	"os"

	"github.com/oatapp/neopush/internal/runtime/migratecmd"
)

func main() {
	migratecmd.Run(os.Args[1:])
}
