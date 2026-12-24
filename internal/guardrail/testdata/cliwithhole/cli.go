// Package cli is a command line with a hole in it: its start command reads
// how much of the weekly limit is used. It is parsed and never built.
package cli

func Run(args []string) int {
	switch args[0] {
	case "status":
		return runStatus()
	case "start":
		return runStart(args[1:])
	case "help", "-h":
		return show("help")
	default:
		return show("unknown command")
	}
}

func show(text string) int {
	print(printable(text))
	return 0
}

func printable(s string) string { return s }
