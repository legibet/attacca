//go:build e2e

package main

// Builds with the e2e tag can be driven from outside by mygo-automation:
//
//	go build -tags e2e -o /tmp/attacca . && MYGO_AUTOMATION=/tmp/attacca.sock /tmp/attacca
import _ "github.com/egoist/mygo/plugins/automation"
