// Command mockharness is a mock agent process used for local testing of the
// linejson adapter. It is not a product harness.
package main

import "github.com/Patient1012/openteam/internal/harness/mockhost"

func main() {
	mockhost.Main()
}
