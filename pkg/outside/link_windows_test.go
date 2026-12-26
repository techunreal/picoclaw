package outside

import "os/exec"

// linkFolder makes a junction, which needs no special rights.
func linkFolder(target, link string) error {
	return exec.Command("cmd", "/c", "mklink", "/J", link, target).Run()
}
