package agent

// compactionStarted lets the open pages say that the chat is being summarized. The returned
// function ends that.
func (al *AgentLoop) compactionStarted(*turnState) func() { return func() {} }

// compactionStored shows the new summary on the open pages.
func (al *AgentLoop) compactionStored(*turnState) {}
