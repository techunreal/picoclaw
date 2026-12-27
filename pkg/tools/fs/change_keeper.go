package fstools

import "context"

// ChangeKeeper runs a change that a file tool makes: reading the file, working out its new
// content and saving it. It can refuse the change, and look at the file before and after.
// path is the file as Target returns it.
type ChangeKeeper func(ctx context.Context, path string, change func() error) error

func (k ChangeKeeper) run(ctx context.Context, path string, change func() error) error {
	if k == nil {
		return change()
	}
	return k(ctx, path, change)
}

// SetChangeKeeper makes every change of the tool go through keep.
func (t *WriteFileTool) SetChangeKeeper(keep ChangeKeeper) { t.keep = keep }

// SetChangeKeeper makes every change of the tool go through keep.
func (t *EditFileTool) SetChangeKeeper(keep ChangeKeeper) { t.keep = keep }

// SetChangeKeeper makes every change of the tool go through keep.
func (t *AppendFileTool) SetChangeKeeper(keep ChangeKeeper) { t.keep = keep }
