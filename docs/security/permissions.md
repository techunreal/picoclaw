# Permissions

PicoClaw asks before an agent does something that the user may not want. The mode is in the header of the chat, counts
for all chats and changes at once.

| Action | Normal | Restricted | Unrestricted |
|---|---|---|---|
| Websites, search, reading | no question | no question | no question |
| Command that only reads (list below) | no question | asks | no question |
| Other command, input for a running command | asks after outside content | asks | no question |
| Message or file to another chat | asks after outside content | asks | no question |
| Scheduled task, `HEARTBEAT.md`, `install_skill` | asks after outside content | asks | no question |
| Tool of an MCP server without `readOnlyHint`, writing to i2c, spi or serial | asks after outside content | asks | no question |
| File in a `.git` folder, in Windows' Startup folder, PowerShell profile or module | asks after outside content | asks | no question |
| Path on another computer (Windows), in a file tool without the workspace restriction | asks after outside content | asks | no question |
| Other file, memory and agent files | no question | asks | no question |

An answer in the same chat is never asked for. Blocked commands, the folder limits and the protection of `AGENT.md` count
in every mode. The question about websites depends only on **Tools > Browser > Sites not on the list**.

**Outside content** means that the chat has read a web page, a search result, a result of an MCP server or of the skill
search, an attached file or image, or the output of a command that downloads something. It counts for the whole chat, also
after a summary and a restart, and for its sub-agents. A chat from before 0.1.73 is judged by its history.

## Commands that only read

- Windows: `Get-ChildItem`, `Get-Content`, `Select-String`, `Get-Location`, `Test-Path`, `Select-Object`, `Sort-Object`,
  `Measure-Object` and their built-in short names such as `ls`, `cat`, `type` and `pwd`.
- Other systems: `ls`, `cat`, `pwd`, `head`, `tail`, `wc`, `grep`.
- The date (`Get-Date`, also with `-Format`; `date`) and plain text (`echo`, `Write-Output`), without a pipe.
- `git status`, `git log`, `git diff`, `git show` with common options.

Every part of a command has to be on the list. Redirections, variables, expressions, script blocks, network paths and
everything unknown count as a change. So does a command whose folder is on another computer. `Get-ChildItem` and `Test-Path`
behind a pipe are asked for, because they take the text of a file as a path. `Get-Content` and `Select-String` do not.

Network paths are asked for because Windows signs in to the other computer as soon as such a path is opened: it learns the
user's name and gets a proof of the password that can be attacked offline.

git can start programs that a repository names. A git command from the list therefore runs with `core.fsmonitor`, hooks,
external diffs, textconv, lazy downloads and embedded bare repositories switched off, and does not look into submodules. When
the repository's own configuration has other than ordinary entries, for example a filter, the command is asked for. A command
that the user allowed runs as it is.

## Answers

- **Allow once**, **Allow until this answer is finished** (for this kind of action, others can be added), **Allow commands
  in this chat** (in memory, until the gateway ends; only in Normal), **Deny**.
- **Always allow this command** is stored in `permissions.json`: exactly this text, this agent, this folder. The list is
  under Config. The file is not part of backups.
- **Do not ask during the next answer** is in the menu of the mode.

A question has no time limit. A new message or Stop ends it. When PicoClaw is closed, the step is not done and the chat says
so. In other channels, such as Telegram, the chat gets a note; the answer is given in the Web UI. `picoclaw agent` asks in the
terminal, and skips the step with `-m`.

Scheduled tasks and the heartbeat never wait. A step without permission is skipped and shown under Scheduled Tasks. A command
that was scheduled directly runs without a question.

## What it does not cover

- **`exec` runs with the rights of the user.** An allowed command can read the key of the gateway in `.picoclaw.pid`, answer
  questions with it, or change `permissions.json`. The file tools, `web_fetch` and the browser cannot.
- Files of the workspace do not count as outside content, also when a cloned repository or an unpacked archive brought them.
  Neither do results from other chats, nor installing packages.
- PicoClaw recognizes a path on another computer by its text. A link in a folder, for example from an unpacked archive, or a
  drive letter that leads to another computer is not recognized.
- A script can change after the command that starts it was always allowed. The same goes for programs in `PATH`.
- Websites are not asked for, so an agent that was tricked can send what it has read in an address.
- Claude CLI, Codex CLI and GitHub Copilot run their own tools. PicoClaw cannot ask there; it only counts the chat as one with
  outside content.
- An MCP server decides itself what it calls read-only.
- Downloads are recognized by the text of the command: a script that downloads something is not.
- Only Windows' and PowerShell's own places for automatic starts are protected, not `.bashrc` and the like.
- Changes of memory and agent files are not shown in the chat.
