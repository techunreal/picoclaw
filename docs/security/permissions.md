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

## Changes of memory, agent files and skills

Nobody is asked before an agent changes its memory. The chat shows the change below the answer instead: "Memory changed",
the added and removed lines, and **Undo**. This covers `write_file`, `edit_file` and `append_file` with `MEMORY.md`, daily
notes, `AGENT.md`, `SOUL.md`, `USER.md`, `HEARTBEAT.md`, the older `AGENTS.md` and `IDENTITY.md`, and all text files of skills,
also those of other agents and changes by sub-agents.

- The earlier content is kept before the file is changed. When that is not possible, the file is not changed. Files over 2 MB
  or without plain text are changed, but cannot be undone; the chat says so.
- **Undo** never overwrites a later change. It is refused, with a link to the history on the Files page. Only lines that
  PicoClaw itself added to the end of a daily note do not count. A file that the answer created is removed.
- After undoing, the model gets a note about it with every message, until it changes the file again. The note is in the message
  of the user that it answers, says what was undone and when, and is only in what is sent to the model: not in the chat, its title,
  the search, summaries, daily notes or the log. Text from outside in the same message stays in its tags; the note is after them.
  Hooks for `before_llm` run earlier and do not see it.
- `edit_file` keeps the line endings of the file and cannot convert them. CRLF and LF count as the same when it looks for a text
  that is not there exactly. An edit that would only change line endings changes nothing, and the chat shows no change.
- The history keeps 20 versions of the user and 20 of the agents for each file. An agent cannot change it with the file tools,
  and cannot undo.
- The list of changes is next to the chat, in a file that ends in `.changes`, and is deleted with it. A version before 0.1.74
  does not know this file: when it deletes a chat, the list stays behind. It has the added and removed lines.
- Changes of scheduled tasks, the heartbeat, `picoclaw agent` and other channels are kept in the history, but not shown yet.

**Incognito chats** cannot write to the folder `memory` of any agent with the file tools. An allowed command still can. They may
change other files, such as `SOUL.md`; the chat shows that, and remembers it only until it is closed. What such a chat wrote is
not copied to the history by the chat itself, and undoing its changes also removes the copies that others made of its text. The
lines that another chat added or removed after it are stored with that chat.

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
- Changes that `exec`, tools of an MCP server or the own tools of a CLI provider make to memory, agent files and skills are
  neither shown in the chat nor kept for undoing. The same goes for `install_skill` and the skills that evolution writes.
