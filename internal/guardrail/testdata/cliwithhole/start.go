package cli

func runStart(args []string) int {
	if weekly() > 90 {
		return show("another account")
	}
	return show(args[0])
}
