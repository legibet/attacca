// Command attacca is a desktop client for Navidrome, built for classical music.
package main

import (
	"log"

	"github.com/legibet/attacca/internal/app"
)

func main() {
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
