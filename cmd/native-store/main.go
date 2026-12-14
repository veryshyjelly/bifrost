// Command native-store is an offline store preflight, not a WhatsApp client.
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/veryshyjelly/bifrost/internal/providers/whatsmeow/devicestore"
)

func main() {
	if len(os.Args) != 2 || (os.Args[1] != "check" && os.Args[1] != "init") {
		fmt.Fprintln(os.Stderr, "use check or init")
		os.Exit(2)
	}
	action := devicestore.Check
	if os.Args[1] == "init" {
		action = devicestore.Initialize
	}
	if err := action(context.Background(), os.Getenv("BIFROST_DEVICE_DATABASE_URL")); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("device schema verified; no session started")
}
