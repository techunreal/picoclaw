# Changelog

All notable changes to this fork of PicoClaw. Versions use the
`0.1.x-fork` scheme; each version is marked with a local git tag.

Earlier versions up to `0.1.27` are recorded as git tags. This file starts
with the first batch that was built locally before tagging.

## [0.1.75.2] - 2026-12-29

### Fixed
- **An answer could be in the chat twice** until the page was reloaded: when a stream failed and the answer came
  without one. Every channel in which answers grow had this, so Telegram and WeCom too. It is sent once now, with
  the name of the model and the size of the context.
- **Three answers that got lost** are sent: the next one after the agent had used the tool `message`, the one to a
  message that was written at the very end of an answer, and the one to the result of a background task when the
  agent had used `message` just before.
- **Changing the model while a sub-agent was about to start could block the chat for good.** The turn, its
  sub-agent and the change waited for each other. The change still waits for the end of the answer.
- A sub-agent in the background that starts during a change of the model waits for it and uses the new model.
  Meanwhile its work time stands still, others can work in its place, and it can be stopped.
- **"Limit 500" in an error was taken for the status 500**, so a busy server got a second request at once. The
  status of the answer comes first, then a number that is written as a status ("HTTP 503", "error 429"), then the
  words, and at last any other number that does not count something ("maximum 512 tokens").
- Antigravity keeps the status of a refused request, also when its message does not have it.
- After `/compact` with a subject, the summary could say that a decision of the user about that subject is not a
  lasting rule.

## [0.1.75.1] - 2026-12-29

### Added
- **When the graphics card of a server at home is full, PicoClaw waits** and sends the request again, three times
  at most, 20 seconds apart. The web chat says "The graphics card is full. Trying again…". A fallback model is
  asked at once. Before, PicoClaw gave up right away, or took it for a chat that is too long.
- **`Retry-After` counts**: when a busy server says how long to wait (429 and 503), the next request is sent after
  that time, and the web chat says "The server is busy. Trying again…". When it asks for more than a minute, the
  chat shows the error and the time at once. The summary of a chat follows the same rules.
- The context meter and **Compact now** are there as soon as a chat is open, also after a reload.

### Changed
- **The chat shows the whole error of a server**, up to 1,000 characters, instead of the first 128 of its JSON.
- What an error is about is found out from its whole message and its code, and from nothing else of the answer:
  a server can repeat the request, and with it words such as "rate limit" that the user wrote.
  The names of the fields may be written in any case, and `error_msg` and `error_code` are read too.
- An error that comes inside of a stream without a status is recognized by its words, as before: a busy server gets
  the next request after a wait, not at once.
- When the server was off while PicoClaw started, the size of the context was only a guess until the next restart.
  Now the server is asked again before a request, at most once a minute, and after the first answer. A size from
  the settings always comes first.
- A stream may be silent for as long as the request timeout of the model, when that is longer than five minutes.

### Fixed
- **A model with several API keys lost its `max_tokens` and its prices.**
- The request for a summary was written down in the summary as a wish of the user, and stayed in every later one.
- "Prompt exceeds max length" was not recognized as a chat that is too long. An error about the length and width of
  an image was taken for one.
- API keys are taken out of the errors of servers that repeat the headers of a request.
- The log had the whole error of Antigravity, also in an incognito chat.

## [0.1.75] - 2026-12-29

### Added
- **`/compact` summarizes the older messages at once**, and `/compact keep the API decisions` says what has to
  stay in detail. The details of the context meter have a button **Compact now**. During an answer it waits for
  the end of the answer; Stop cancels it.
- **The chat shows where it was summarized**: "Older messages were summarized · 43k → 17k". A click opens the
  summary. The line stays after a reload and on other devices and never goes to the model. While the summary is
  written, the chat says "Compacting…".
- A model can have its own percentage for summaries: a switch in the settings of the model, off by default.

### Changed
- **A chat stays as it is until its prompt fills the percentage in Config (75).** Then everything but the newest
  messages becomes one summary, which takes in the earlier one. Before, parts of every chat were summarized once
  it had some 40 messages, however much room was left, and the percentage did nothing.
- The size is checked before every request, so an answer that reads many files is summarized while it works,
  also in sub-agents. Before, it was checked only at the start.
- **The model of the chat writes the summary.** Before, the model of the default agent did, so text of a chat
  with a local model could go to another provider.
- When no summary can be written, nothing is left out as long as the chat fits, and the chat says so. Before, the
  oldest messages and summaries were left out without a word.
- **The start of the prompt stays the same from message to message**, so a server can use what it has already
  read. The time and the sender moved from the system message to the end of each message of the user, and a chat
  keeps the daily notes that it began with until the next day, a summary, or a change of them.
- Prompt sizes are corrected with what the model reports. The estimate was up to one and a half times too high.
- The context meter counts what the model reads, so it goes down after a summary, and "Summarize at" is the size
  at which it really happens. "Compress at" is gone.
- `short_expand` also shows the results of tools, part by part, so an agent can get them back after a summary.
- The number of messages does not start a summary any more. The setting is gone from Config; it is still read.
- The event `agent.context.compress` also has the sizes before and after.

### Fixed
- An error of the provider about another setting, such as a `max_tokens` that the model does not allow, was taken
  for a chat that is too long. Now only errors about the length of the prompt make the chat shorter; for all
  others the user sees what the provider said, and nothing is summarized or left out.
- The error of llama.cpp and some other servers about a prompt that is too long was not recognized.
- An answer that was cut off by something other than Stop could write the shortened history of the model over the
  chat file, so older messages were gone from the chat.
- `short_grep` said that it searches the present chat, but it searched the chats of all agents.

## [0.1.74.1] - 2026-12-28

### Changed
- `edit_file` always keeps the line endings of the file, so it can no longer convert them. `write_file` can.
- Hooks for `before_llm` do not see the note about undone changes.

### Fixed
- **After Undo, the agent could still say that its text is saved.** The note about it came before the whole
  chat and without a time, so a model could take it for something older. It is now in the last message of the
  user, only in what is sent to the model, and says what was undone and when. Changes of the same file that
  were undone one after another are all named.
- **`edit_file` did not find several lines in a file with Windows line endings (CRLF).** It now finds them, and
  new lines get the line endings of the file. Before, such a change could also leave single lines with other
  endings, and an agent that gave up on the tool could change the file without the note in the chat.
- `edit_file` said "File edited" when old and new text were the same or differed only in line endings. It now
  says that nothing was changed.

## [0.1.74] - 2026-12-28

### Added
- **The chat shows what an answer changed in memory, agent files and skills.** Below the answer it says
  "Memory changed", with the added and removed lines and **Undo**. It stays after a reload, on other
  devices and when the answer was stopped, and includes the changes of sub-agents.
- **Undo puts the file back**, and removes a file that the answer created. When someone changed the file
  since then, nothing is overwritten: the chat says so and links to the history on the Files page. On
  every open page the note changes to "Undone".
- After undoing, the agent knows that its change is not saved.
- The Files page shows which versions an agent had written, and the history of daily notes, skills and
  other files of skills that are gone. They can be restored.

### Changed
- **The Files page, the Skills page and the agents share one history.** Versions from the Skills page were
  kept but shown nowhere. Each file keeps 20 versions of the user and 20 of the agents, so that agents do
  not push out what the user saved.
- When the earlier version of such a file cannot be kept, the agent cannot change the file.
- With the memory switched off, an agent writes to it only when the user asks for it.
- Deleting an agent for good also deletes the earlier versions of its files.

### Fixed
- **An incognito chat could write to the memory.** The agent was even told to save what seems memorable.
  Now neither the chat nor its sub-agents and scheduled tasks can write to memory or daily notes with the
  file tools.
- Sub-agents read the memory and the daily notes although the memory was switched off, also in incognito
  chats.
- Two chats that wrote to the same daily note at the same time, or a chat and the automatic note, could
  lose one of the changes. The Files page could overwrite what an agent was just saving.
- A version that was saved again kept its old date and was the next to be deleted.
- When an agent searched DuckDuckGo several times at once, a search could be turned away as "busy"
  although there was still room in the queue. It now waits for its turn.

## [0.1.73.1] - 2026-12-27

### Fixed
- **An incognito chat cannot be opened as an ordinary chat any more.** "Open the chat" in a question
  did that on another page or after a reload: the chat could then use the memory, its ID was stored
  in the browser, and it was not closed when the user left it. The question now says "From an
  incognito chat" and can still be answered on every device.
- A message to an incognito chat always counts as incognito, also without the mark of the page and
  after a restart of the gateway. So do its sub-agents and scheduled tasks, also when the message was
  written during an answer. The memory of such a chat cannot be switched on, and a chat that was
  closed is not started again.
- The heartbeat no longer takes an incognito chat for the last chat, whose address is saved.
- The button "1 question waits for you" covered the name of the agent and the choice of the model. It
  has a row of its own now, and the text of the chat stays where it is read.
- **The log gets nothing of an incognito chat.** The output of a failed tool, wrong arguments and the
  text of a crash were written with the usual log level; search texts, file names, the request to the
  model and its thoughts with the levels "info" and "debug".

### Changed
- `Get-Date` and `Write-Output` or `echo` with plain text no longer need permission after reading web
  pages. With options, variables, a redirection or a pipe they still do.
- In ordinary chats the log says why a command failed, such as "exit code 3" or the rule that blocked
  it, and no longer repeats its output. Errors of MCP servers are shortened in the same way. The chat
  still shows everything.
- The log no longer has the start of a transcribed voice message or the name of an attached file that
  could not be read.

### Security
- **Reading no longer reaches another computer without a question.** On Windows, opening a path such
  as `\\server\share` signs in to that computer: it gets the user's name and a proof of the password
  that can be attacked offline. In 0.1.73, text from a web page could trick an agent into that without
  a question. PicoClaw now asks for:
  - reading commands whose network path is split by quotes (`Get-Content /""/server/share/x`) or
    written in Windows' inner form (`\??\UNC\server\share\x`)
  - `Get-ChildItem` and `Test-Path` behind a pipe, because they take the text of a file as a path
    (`Get-Content list.txt | Get-ChildItem`)
  - every command in a folder on another computer
  - `read_file`, `list_dir`, `load_image`, `send_file`, attachments of `message` and the tools that write
    files, when the path is on another computer and the workspace restriction is off. With the
    restriction such paths were and are refused.

## [0.1.73] - 2026-12-27

### Added
- **PicoClaw asks before an agent changes something.** The mode is in the header of the chat:
  - **Normal** (default) asks for commands, messages to other chats, scheduled tasks, new skills
    and tools of MCP servers, but only once the chat has read a web page or an attached file.
    Research and programming without the internet are never asked for.
  - **Restricted** asks for every change and every command.
  - **Unrestricted** never asks. A warning comes before it is switched on.
- **A question waits as long as it takes.** It shows the whole command and opens on every
  signed-in device; the first answer counts. Other chats go on, Stop works, and a new message
  withdraws the question. The page title says how many questions wait, as in "(1) PicoClaw".
- Permission can be given once, until the answer is finished, for the commands of a chat, for the
  next answer, or for good for exactly one command. Config lists the commands that are always
  allowed.
- **Scheduled tasks skip what they may not do** and say so, with "Allow for this task". What a task
  may do can be chosen when it is created. The heartbeat skips such steps too.
- Telegram and other channels get a note when a question waits in the Web UI. `picoclaw agent`
  asks in the terminal, and skips the step with `-m`.

### Changed
- **A new installation opens all public websites in the browser tool without asking.** Settings
  that exist are kept. Devices at home and PicoClaw itself stay closed.
- With "Ask for permission", a question about a website is no longer refused after 90 seconds.
- The time limit of a sub-agent stands still while the user is asked.
- The file tools cannot change PicoClaw's settings, its keys and the stored chats.
- Going back to 0.1.72 ignores the permissions; it does not ask.

### Fixed
- **A stopped command no longer runs its next step on Windows.** With `a; b`, `b` could still start
  after Stop, after the time limit or when a background command was ended.
- Stop and the time limit no longer wait for a program that cannot be ended and keeps the output
  of the command open.
- Stop and the time limit also end a program that the command left in the background with its output
  open. When the shell itself had already ended, that program went on, and Stop waited for it.
- Stop also ends the sub-agent that an answer waits for. Until now it went on for up to five minutes.
- A message that came at the very end of an answer could leave the chat counted as idle, so that two
  answers were written at the same time.
- With process isolation switched on, no command started on Windows.

### Security
- git commands that run without a question do not start programs that the repository names, such as
  `core.fsmonitor`, hooks, external diffs and filters.
- **This is no complete protection.** An allowed command has all rights of the user, also to change
  the permissions. What is not covered is in `docs/security/permissions.md`.

## [0.1.72] - 2026-12-26

### Added
- **Text from outside is marked for the model.** Files, web pages, search results, command
  output, attached files and the results of other agents go to the model in tags, with the rule
  to treat them as information and not as instructions. Images get a short note. The chat, the
  session files and the database keep the original text, so older chats are covered as well.
  Skill files are not marked.
- **Config > Agent > Mark outside content as untrusted** switches it off. It is on by default,
  also when the config does not have the field. A change takes effect after the gateway restarts.

### Changed
- **"Prefer Native Search" is now a search engine of `web_search`.** The provider gets a request
  of its own with only the search query: no chat, no system prompt, no memory and no other tool.
  Its result is a normal search result, and the other engines follow when it fails. Every such
  search is an extra request that the provider may charge for. It works for OpenAI, for Azure
  addresses that end with `/openai/v1` and are set up as an OpenAI-compatible model, and for
  Codex. It was not tried with a real account.

### Fixed
- An update on Windows left the downloaded file of about 60 MB in the temporary folder.
- A summary that PicoClaw makes without the model could end in the middle of a letter.

### Removed
- The search inside the chat request. For normal OpenAI models it used a tool that Chat
  Completions does not document.
- The old session history menu, which no page showed any more.

### Security
- When the model did not write a short enough summary, the text of tool results and files got
  into the system prompt. It is left out now. The model that summarizes is told not to turn
  instructions in such text into tasks.
- The automatic daily note no longer takes text of attached files.
- **This lowers the risk of prompt injection and does not rule it out.** A model can still follow
  marked text. What is not covered is in `docs/security/outside_content.md`.

## [0.1.71] - 2026-12-26

### Changed
- **Config > Signed-in browsers says "PicoClaw's computer" when you look at the list on another
  device.** "This computer" is only shown on the computer that runs PicoClaw. It depends on
  where the page is open now, not on where it was used before.

### Fixed
- **"Last used" no longer depends on the clock of the device.** A phone whose clock was a
  little behind showed "Last used in a few seconds". The time is now counted with the clock of
  PicoClaw's computer and is never in the future.
- "Sign out all others" did not always say that the computer that runs PicoClaw will ask for
  the password: the warning was missing when another browser on that computer was signed in, or
  when browsers from before 0.1.70 could still be.

### Development
- The tests no longer leave two firewall rules in Windows with every run. Tests that listen on
  the whole network run in a copy of the test program that always has the same path
  (`%TEMP%\picoclaw-tests\listen.test.exe`), one at a time. On CI and Linux they run as before.

## [0.1.70] - 2026-12-26

### Added
- **Every browser has its own sign-in.** Until now all of them shared one key, and signing
  out anywhere signed out everybody. The button in the header now signs out only this
  browser.
- **Config > Signed-in browsers** lists them with the kind of browser and device, the address,
  the sign-in and the last use. You can give a browser a name and sign out one, all others
  or all. The chat connection and the running requests of a browser end at once, and its page
  goes to the login. An answer that is being written is still finished and saved.
- **Photos over 7 MB are made smaller** instead of refused. The direction of the photo is
  kept, a transparent picture stays transparent, and the page says that it added a smaller
  copy. A HEIC photo becomes a JPEG where the browser can open it.
- Text can be written and files can be added while the chat is not connected. Only sending
  waits, and the page says why.
- The text comes back when a phone closes the page while its camera is open. Files do not,
  but the page names them. An incognito chat stores nothing.

### Changed
- A sign-in lasts until it is ended, the password is changed or it was not used for 400 days.
  Before, it ended after 31 days.
- **After you sign out on the computer that runs PicoClaw, opening PicoClaw asks for the
  password there,** also after a restart, until you sign in there again. Signing out all
  others or changing the password on another device counts as signing out on the computer.
- Buttons that appear under the mouse are always visible on touch screens, and large enough.
  Those of a message are below its text.
- **Update from 0.1.69:** nobody is signed out. Each browser gets its own sign-in when it is
  opened; the old shared key can be exchanged for at most 31 days. Going back to 0.1.69 needs
  the password once, and 0.1.69 signs in its own browser again without it.

### Fixed
- **A photo chosen on a phone no longer disappears.** It was dropped without a word when the
  chat was still reconnecting after the camera or the gallery was closed. Every file that is
  not added is now named with the reason.
- The chat reconnects at once when the page comes back to the front or the network returns.
- **A message is no longer lost on a connection that only looks open,** as after a phone slept.
  The connection is checked before the message is sent. When it breaks before PicoClaw has
  confirmed the message, the page says so and offers to send it again; it never does that on
  its own.
- "Restart launcher" no longer opens another browser tab.

### Security
- The disk has only hashes of the sign-in keys (`launcher-sessions.json`), no longer the key
  itself. The file is not part of backups and is never restored from one.
- Backups leave out the files with credentials also when the workspace is PicoClaw's own folder.

## [0.1.69] - 2026-12-25

### Added
- **The restart button works for every launcher.** The new launcher gets the options, the
  environment and the folder of the old one, so `-port`, the config path and `PICOCLAW_HOME`
  are kept. Until now another folder could be opened.
- The page follows to the restarted launcher, also from a phone and to another port. When a
  device cannot reach it any more, for example after LAN access was switched off, the page
  says why instead of waiting.

### Changed
- **The chat accepts only PicoClaw's own address** when `allow_origins` of the Pico channel
  is empty. A filled list, `*` included, works as before, and so do programs that connect
  to the gateway with their own token. A reverse proxy that changes the Host header has to
  set `X-Forwarded-Host`, or its address has to be in `allow_origins`.
- **The browser tool does not open the local network on its own,** also when all sites are
  allowed. A device opens when its private IP address or local name is listed or allowed in
  the dialog, which now says that it is a device in the home network. The rules are in
  `docs/reference/tools_configuration.md`.
- A public name that leads to a private address is refused by the browser tool, also when
  the name is allowed.
- The launcher sends `Referrer-Policy: same-origin` instead of `no-referrer`. Other sites
  still get nothing. With `no-referrer`, Firefox and Safari hide the origin of some requests,
  and PicoClaw could have refused its own page.
- The browser tool ignores `HTTP_PROXY` for plain HTTP, as it already did for HTTPS.

### Fixed
- **A failed restart no longer leaves you without PicoClaw.** The old launcher ends only
  when the new one serves the page. If the new one fails, the old one keeps running or
  opens its page again, and the page shows the reason.
- The new launcher no longer gives up when the old one needs more than eight seconds.
- IPv6 addresses in the browser tool's list work.

### Security
- **Other web pages can no longer change settings or open chats.** Browsers send the
  session cookie from every port of the same computer, so any local web page could use it.
  Requests that change something are refused when they come from another page, with a text
  for the user and a line in the log. Two GET requests that save credentials (the WeChat
  and WeCom logins) are included.
- **The browser tool checks the resolved address of every connection,** so a name cannot be
  pointed at the router, another device or this computer. The launcher and the gateway
  are never opened, whatever is allowed.
- The browser tool's proxy gives redirects back to the browser. It followed them itself, so a
  page could read another site under its own name.
- **Commands cannot leave the workspace through network paths** such as `\\localhost\c$\...`
  and `\\server\share`, or through the current folder of another drive (`D:file`). Found by
  the new Windows tests for everything that was only tested with a Unix shell.

## [0.1.68] - 2026-12-25

### Added
- **A button that goes to the end of the chat.** It shows above the message box once the page
  is at least 100 pixels above the end, moves there smoothly and follows the answer again.
  With reduced motion it moves at once. It works with the keyboard and has a name in
  every language.

### Changed
- **New voices need 64-bit Python 3.11 to 3.14,** because onnxruntime supports no others.
  Another version is refused before anything is downloaded. Installed voices are not
  affected.
- A new voice gets a Python environment of its own version in `tts/venvs`. Installed voices
  keep theirs, also those in `tts/venv`, and installing another voice no longer changes
  their packages. A voice installed with 0.1.68 has to be installed again after going back
  to an older version.

### Fixed
- **The chat stays at its end.** The page took its own late scroll events for the user's when
  more text or the row of message buttons came in between, and then stopped following.
  It also did not move when an image finished loading. Now only the user stops it, with
  the wheel, touch, the keyboard or the scroll bar, and sending a message always goes to
  the end.
- **A thinking, tool or code box opens where it was clicked.** At the end of the chat its
  header moved up, away from the pointer. It now stays, also while an answer arrives; the
  page stops following and shows the button to the end. Closing a box does not stop
  following.
- **The local voice ends with PicoClaw.** `python.exe` stayed behind with the loaded model. On
  Windows it now ends with the last PicoClaw process that uses it, also after a crash or a
  forced end. The launcher and the gateway share the voices: neither stops one that the
  other uses, at its own end, after ten idle minutes or when the voice seems to hang.
  On other systems a voice can stay behind after a forced end.
- A voice that starts no longer holds up the status page and the other voices.
- The voice page opens faster. On Windows every stopped voice held it up for two seconds.
- Stopping a voice no longer needs `taskkill`, which could take more than a minute on a busy
  computer.
- Stopping a voice can no longer end another program that has just got its process ID.
- A voice that does not get ready in time is stopped, and its process ID is cleared.
- A voice that an older version left running is checked and then replaced.
- An installation that was interrupted no longer leaves pip running, and the next one starts
  from a clean environment.
- The list of installed voices could lose entries when the launcher and the gateway wrote it
  at the same moment. It is now changed under a lock and in one step.
- **Read-aloud falls back to the browser voice** in "auto" mode when the audio cannot be
  played. The browser voice was started and stopped at once, so nothing was heard.

### Security
- **Everything that a new voice downloads is pinned.** Python packages come from a lock file
  with hashes, models and phonemizers from fixed commits with SHA-256 checksums. The
  phonemizers are built offline with a pinned setuptools.

## [0.1.67.1] - 2026-12-25

### Added
- A chat whose messages cannot be loaded has a "Try again" button.

### Changed
- **Leaving an incognito chat ends it.** Its connection is closed, its turns and subagents
  are stopped and its messages are dropped from memory. The page asks first, but only
  while something is still running. Closing or reloading the tab works as before.
- A one-time task that fails stays in the list with its error. It was deleted, so nobody
  saw that it had failed. An incognito task keeps only its row, without its text.
- The note that an agent gets with the result of a background task no longer looks like a
  system message. Some models took it for a prompt injection. Results from older versions
  are shown like new ones; their records are not changed.

### Fixed
- **Images no longer fill the context.** The whole base64 data of an image was stored as the
  text of its message. It went to the model as text in every later turn and into
  summaries, and what the user had written next to the image was lost for the model and
  for the search. The text is now what the user wrote and a note such as
  `[image: image/jpeg, 2.9 MB]`; the image itself still goes to the model. Records of older
  versions are not changed, but their data is left out when they are read.
- **Models read their own tool calls again as they wrote them.** In later turns the
  sentence before a tool call was replaced by `[tool_use: ...]`, and every result was
  wrapped in `[tool_result for ...]`. Records of older versions do not have the sentence;
  it stays empty. The search still finds tools by name and arguments.
- **A failed scheduled task no longer shows "Last run OK".** This covers model errors,
  commands that fail or are refused, and tasks of a deleted agent.
- **Switching chats never shows messages of another chat.** They stayed on screen until the
  next history had arrived, and for good when it could not be loaded. Switching twice
  could also store the messages of one chat under another. A reload that cannot load
  the last chat does not forget it any more.
- **After a lost connection the last answer is complete.** An answer that ended in the
  meantime was missing or stayed half done until the page was reloaded.
- **A reload during an answer shows the thinking box at once,** with everything that was
  written so far. It used to appear only when the model wrote more.
- Regenerate and edit replace the history and drop its summary in one step. A write error
  between the two could leave the new history with the old summary.
- A chat in which the user wrote nothing is named after its first text, not "(empty)".
- Two chats that needed the search database for the first time at the same moment could
  use a part of it that was not completely set up yet.

### Tests
- Tests since 0.1.66 wait for the result itself instead of a short time, because a busy
  computer can need longer. Two of them failed on GitHub.
- The tests that start the gateway hold its lock, so they no longer race with each other.

### Security
- Errors of incognito turns and tasks are not written to the log or the task file. A
  provider can repeat the question in them.

## [0.1.67] - 2026-12-23

### Added
- **"Clean up chat database" on the Backup page.** Older versions kept the messages of
  deleted chats and agents in the search database, where agents could still find them.
  The page counts them; they are deleted only after a confirmation, and the file is made
  smaller. It stops when a chat file or an agent folder cannot be read, because a chat
  that still exists could be deleted by mistake.
- The dialog for deleting an agent says how many chats and scheduled tasks go with it.
- Scheduled tasks from an incognito chat have an "Incognito" badge on the Automation page.

### Changed
- A recurring task keeps its ten newest runs. They were stored for good, although the Web
  UI never shows them. Removing a task also removes its runs; the run of a one-time task
  stays.

### Fixed
- **After a reminder ran, the sidebar and the history showed the reminder instead of the
  chat it was made in.** The chat itself was still on disk and is shown again.
- **The result of a background sub-agent stays in the chat that started it.** It was
  stored in the main session of the default agent: it disappeared after a reload, and
  the agent that had asked for it did not see it in the next question. A result that
  arrives while a turn is running joins that turn.
- A sub-agent whose result arrived no longer logs `agent.subturn.orphan` as an error. A
  result that is really lost still does.
- **Regenerate and edit change everything or nothing.** When the search database could
  not be rebuilt, the model lost the whole history or saw the old answer again, and
  nobody was told. Now the chat shows an error and the old answer comes back. They also
  no longer take the result of a sub-agent for the last question of the user.
- Chats that wrote at the same moment could fail with `database is locked`. The wait time
  was set for only one of the database connections.
- The WAL file of the search database is emptied on start, on close and after a deletion.
  It used to keep its largest size.
- Deleting an agent no longer deletes the files of another agent that uses the same
  folder or a folder inside it.

### Security
- **A deleted chat is really deleted.** Only its session files were removed. Its messages,
  summaries and search index now go too, also from unused parts of the database files. A
  running turn and the sub-agents of the chat are stopped first; if they do not stop,
  nothing is deleted and the chat says so.
- **A deleted agent is really deleted,** with its chats and its scheduled tasks, also when
  the gateway is off. Another agent with the same ID does not inherit the tasks. Until
  the next restart the gateway used to go on answering as the deleted agent, which could
  also schedule tasks and write files.
- **A reminder made in an incognito chat runs in incognito.** Its runs were stored in the
  session files, the search database and the log. The text of the task has to stay in
  `cron/jobs.json` until it has run, or a restart would lose it; the agent says so. When
  the chat is closed, the result is dropped and the task shows "Chat closed". Other chats
  cannot read the text through the `cron` tool.

## [0.1.66.1] - 2026-12-23

### Changed
- The "Allow Commands" setting says that the check of commands is not full protection.
  A script or program that an agent starts can still reach other files.

### Fixed
- **The preview of an agent bundle knows the main agent when `agents.list` does not name
  it.** It said "no such agent here" although the gateway always creates main. Now the
  warning is shown and main can be ticked; it stays off until you do. Agents that may
  hand work to such a main can also be saved on the Agents page.
- **`exec` on Windows no longer blocks `git diff HEAD~1` and full paths of the agent's own
  files** such as `type "C:\...\workspace\my file.txt"`. `~` means the home folder only at
  the start of a path, and a full path is compared as a whole, spaces included. Paths
  outside, in the home folder, in a neighbor folder with a similar name or behind a
  link stay blocked.

### Security
- **An agent can no longer give itself more tools through its own `AGENT.md`.**
  `write_file`, `edit_file` and `append_file` refuse a change that adds a tool or an
  MCP server, removes one of these lists or breaks the header, under every name the
  file can have. Text, other fields and shorter lists can still be saved, and the Web
  UI and imports are not affected. An agent that may use `exec`, or an MCP server that
  writes files, can still change the file.
- **`cron` no longer runs commands for an agent without `exec`.** Such an agent cannot
  add a command, put one into a task, or change, reschedule or enable a command task.
  The permission is checked again when the task runs, also right after `exec` was
  removed from `AGENT.md`. A command task without a saved owner, from an older version,
  does not run and says why.
- **A scheduled message now runs as the agent that scheduled it.** It used to run as the
  default agent, usually main, with all of its tools. Tasks from the Web UI and tasks
  without an owner still use the default agent. If the agent was deleted, the task does
  not run.
- An agent can no longer change the message or command of a task that belongs to another
  agent. It can still disable or remove it. An agent that rewrites a task without an
  owner becomes its owner.
- The file tools no longer write to `cron/jobs.json`, where an agent could have added a
  command by hand. The `cron` tool, the Web UI and `picoclaw cron` keep working.
- **`exec` follows links and `cd` when it checks a command.** Windows junctions, links
  without a target, links named without a slash, paths with backslashes such as
  `type out\secret.txt`, and `cd ..` led out of the workspace. The `cwd` parameter did
  too. A link that cannot be resolved is refused. `cd repo; ...; cd ..` keeps working.
- The file tools could read and write outside through a junction in an allowed folder,
  such as the shared skills folder. Inside the workspace they already refused it.
- When you import an agent bundle, every agent it wants to hand work to that can run
  shell commands starts unticked, like main and `"*"`.

## [0.1.66] - 2026-12-23

### Added
- **"Import agent" shows what a bundle asks for before anything is saved:** model,
  tools, skills, the agents it may hand work to with the name of your own agent
  behind each ID, MCP servers and the number of files. Shell commands (`exec` and
  `cron`), "all tools", `allow_agents: "*"` and the main agent are marked and stay off
  until you tick them. The server refuses an import that was not reviewed.

### Changed
- CI writes the name and a short error of every failed test as a GitHub
  annotation, so the reason can be read without signing in. Only short error lines
  are copied, and anything that looks like a credential is hidden
  (`scripts/ci-annotate`).
- CI checks the Web UI with Node 24. Node 22 sorts the `node:test` import
  differently and reported four correctly formatted files.

### Fixed
- **Commands work in a workspace that is opened under a short Windows name or
  through a link.** With a folder such as `C:\Users\RUNNER~1\...`, or a symbolic
  link to the workspace, the `exec` guard blocked the workspace's own files as
  "path outside working dir". It now compares real paths on both sides.
- Two evolution tests failed now and then because they removed their folder while a
  skill profile was still being written. They now wait for it.
- **A failed Web UI test fails CI again.** The step that writes the test log lost
  `pipefail`, so it stayed green when a test failed.

### Security
- An imported agent bundle no longer gets every tool, `exec` included, when its
  AGENT.md has no `tools:` field or is missing. It gets the same safe tools as an
  imported profile.
- The settings of a bundle are checked like those of every other agent. Models and
  target agents that do not exist here are left out.
- Importing a profile over an existing agent keeps the tools of that agent. Before,
  a profile without a list gave a restricted agent every tool. A change is shown as
  added and removed tools and has to be confirmed, in the dialog and on the server.
- A new agent from a profile gets `exec` and `cron` only when you tick them.
- A bundle can no longer replace the locked `picoclaw-agent` skill.
- ClawHub skills are checked before they are downloaded. A skill that is flagged as
  malware is refused, and a skill that could not be checked needs a separate approval
  in the Web UI. The agent tool `install_skill` refuses suspicious and unchecked
  skills, because nobody can approve them there.
- Skill archives that ClawHub points to are only downloaded over HTTPS from
  `github.com` or `codeload.github.com`, redirects included, and without the ClawHub
  token.
- Profile, skill and bundle uploads stop at their size limit and answer with 413. A
  slow profile upload no longer blocks other settings changes. The Web UI checks the
  size before it sends a file, so that the reason is shown.
- A skill ZIP may hold at most 5,000 entries and 200 MB, counted while it is
  extracted. After an error no extracted files are left.
- "Fetch models" reads at most 4 MB and its errors no longer quote the answer of the
  server.
- The text of a PDF is read page by page and stops at 64 KB, after 10 seconds or at a
  page that unpacks to more than 32 MB. At most two PDF files are read at a time. A
  file that makes the parser hang in a single step cannot be stopped, but it can only
  take one of these two places until the launcher is restarted.
- The `exec` guard follows a symbolic link in the workspace also when the file
  behind it does not exist yet. Before, a command could create new files outside the
  workspace through such a link.

## [0.1.65] - 2026-12-22

### Added
- `scripts/check-all.ps1` runs every check with one command and prints a table:
  build, vet, test, golangci-lint, govulncheck, encoding, tsc, eslint, prettier
  and the UI tests. The tool versions are fixed. golangci-lint moved to 2.16.0,
  which can read Go 1.27, and only keeps the rules that find mistakes.

### Changed
- One GitHub Actions workflow, `ci.yml`, replaces the nine from upstream. On every
  push to `main` and every pull request it runs the Linux tests with the race
  detector, the Windows build and tests, lint, govulncheck and the Web UI checks.
  It needs no secrets and can only read the repository. The Docker-backed
  integration suites are now run by hand.
- Every text file uses LF line endings on all systems, and the files that did not
  match the formatters were formatted once. Nothing else changed: the built Web UI
  is the same line by line, apart from the order of CSS class names.
- `go.mod` names Go 1.27.5 as the toolchain, so every build uses it. The minimum
  language version went from 1.25 to 1.26 because `golang.org/x/net` requires it.

### Fixed
- **Results of background sub-agents are not lost when the parent turn ends.** A
  result that arrived at that moment could be written to a channel that was just
  being closed, and results that were already queued disappeared without a trace.
  Now the parent either reads a result or it is reported with an
  `agent.subturn.orphan` event. A sub-agent that crashes reports the failure to
  its parent instead of an empty result.
- Three tests had data races of their own, and a text-to-speech test only passed
  on Windows. The tests now pass on Linux with the race detector.

### Removed
- Nine functions that nothing called.

### Security
- Updated `golang.org/x/net`, `brotli`, `klauspost/compress` and `gomarkdown`.
  govulncheck found 12 vulnerabilities in them that this code can reach; now it
  finds none. The other `golang.org/x` packages moved only as far as these need.

## [0.1.64.2] - 2026-12-22

### Changed
- **A stopped answer stays in the chat.** The text shown so far is kept with a
  "Stopped" note, also after a reload, together with the question and the tool
  calls that had finished. Stopping used to remove the whole turn from the saved
  chat. Unfinished tool calls are not saved, and incognito chats keep the text in
  memory only. The note replaces the separate "Task stopped" message in the Web
  chat; other channels still get that message.

- **Reasoning and tool calls are set on the Config page.** The new "Chat display"
  section replaces the selector in the chat header, which was missing on narrow
  screens. Each of the two can be hidden, collapsed or expanded; reasoning starts
  expanded and tool calls collapsed. The choice applies at once and stays in the
  browser. What was hidden before stays hidden. A collapsed tool block shows the
  sentence that the model wrote before it used the tool.

### Fixed
- Regenerate after a stop replaces the stopped answer. It used to remove the
  previous question and answer instead.
- A reasoning or tool-call block that was opened or closed by hand keeps its state
  while the answer is still arriving, and its arrow is always visible.
- Stopping while the app waited to retry a failed model request no longer ends in
  an empty or default answer.
- **Stopping a command works on Windows.** Programs started by the shell kept
  running, and the turn stayed busy until they ended by themselves. The same
  happened after a command timeout.
- **Reloading the page no longer kills a streaming answer.** Without an open page
  the turn failed with "no active connections" and the answer was lost. The turn
  now goes on, the reloaded page shows the rest, and the answer is saved.
- A reload opens the same chat again when it was the first one of the page. It
  opened an empty chat instead, for example after an incognito chat.
- **The chat header fits narrow windows.** With a long model name the model
  selector covered the agent name and the memory switch, for example at 640 pixels
  or at 800 pixels with the sidebar open. Long names are now shortened, and the
  labels of the other buttons disappear when there is no room for them.
- **The stop button stays until the turn ends.** It disappeared as soon as the
  first text arrived, for example before a tool call, and in incognito chats it
  did not come back. Typing a message still turns it into the send button.

## [0.1.64.1] - 2026-12-22

### Changed
- **Streaming is on for every model by default.** Only an explicit
  `"streaming": {"enabled": false}` turns it off, and that value is now kept when
  the config is saved, also for models with several keys. The model dialogs and
  the models API follow the same rule. The channel switch works as before.
- Streams ask for token usage (`stream_options.include_usage`). When a server
  rejects the field, the request is sent once without it, and this is remembered
  for that model until the application restarts.
- A failed stream no longer causes an immediate second request on HTTP 401, 402,
  403 and 429 or on connection errors.
- **Fewer DuckDuckGo requests, fewer blocks.** Two seconds between requests was
  not enough: a real session was blocked on the seventh search. Requests are now
  eight seconds apart, and a search that would wait longer than 30 seconds uses
  the next provider. Both limits are in the config (`min_interval_seconds`,
  `max_wait_seconds`) and on the Web Search settings page.
- After a block the same request is never repeated, and searches waiting in the
  queue go to the next provider at once. The cooldown starts at 60 seconds and
  doubles up to 10 minutes while blocks repeat. The pause between requests also
  doubles, up to 30 seconds, and shrinks by 2 seconds per successful search.
- The `web_search` description asks the model to combine similar queries and to
  avoid unnecessary parallel searches.

### Added
- DuckDuckGo results are kept for 10 minutes, in memory only, for the same query,
  date filter and result count. The cache holds at most 128 results. Errors and
  empty results are not kept.
- Every web search logs one line per provider with only the provider name and the
  outcome: `success`, `cache`, `fallback`, `blocked`, `cooldown`, `busy`, `empty`,
  `error` or `canceled`. It is a warning, so it shows at the usual log level.

### Fixed
- Streams now give the same result as normal responses: a server that ignores
  streaming no longer produces an empty answer, parallel tool calls are not mixed
  up or lost, thought signatures and errors sent inside the stream are kept, and
  the request timeout applies until the answer starts.
- Stopping a turn cancels a search that is waiting in the queue. It no longer
  goes on to the next provider or uses up a place in the queue.
- **Search queries stay out of the log.** Failed searches, `web_fetch` and skill
  searches wrote the full URL or the server's answer, including the query, to
  `gateway.log`. The log now gets only the reason, such as the status code or the
  network error, for every search provider and in every chat. URL queries are also
  removed from the logged errors of all other tools. Existing logs are untouched.

## [0.1.64] - 2026-12-22

### Fixed
- **Self-update stays on this fork:** `picoclaw update` and `/api/update` now
  default to `techunreal/picoclaw`. They used to install the upstream release
  over the fork. A missing release or an unsupported release URL is reported as
  an error, and GitHub hosts are matched exactly.
- **Leaked tool-call text:** a textual tool call without arguments no longer takes
  the ID and arguments of the next one, and repeated IDs are made unique.
- Mentions such as `[tool_use: ...]`, a tag inside a sentence, and markup in code
  no longer delete the rest of the answer. Unfinished tool calls stay hidden and
  are never executed.
- `</think:ID>` cleanup never leaves an empty answer. The chat page now uses the
  same rules as the gateway, checked by one shared test table (`pnpm test`).
- **Regenerate/edit during a running turn** is refused with a clear message
  instead of being queued as a normal message. The chat restores what it had
  removed. The buttons now follow a new `turn.state` signal, so they return only
  when the whole turn has ended, also after an error, a stop or a reconnect.
- **Incognito chats stay off the disk.** Their messages were stored in the
  `seahorse` database, and a chat evicted at the 64-session limit was written to
  the normal session files. Results of background tasks started in an incognito
  chat, evolution records and log previews are covered too. An incognito chat
  that is still in use is no longer the first one to lose its context.
- **Local TTS no longer kills unrelated programs.** The process ID saved for a
  voice server could belong to another program after a restart. The process is
  now stopped only when its command line shows it is that server; otherwise only
  the saved ID is cleared.
- **Importing an agent with a long ID no longer hangs.** When an ID of 54 or
  more characters was already taken, the search for a free one never ended and
  blocked all further settings changes. The ID is now shortened to make room for
  the suffix, and the search is limited.

### Security

- **Releases are built with Go 1.27.5.** This closes the six standard library
  vulnerabilities that `govulncheck` reported for Go 1.27.4. Findings in
  dependencies such as `golang.org/x/net` are not part of this release.

## [0.1.63] - 2026-11-28

### Added
- **Edit last user message:** the newest user bubble has a pencil icon that
  opens an edit dialog for its text and attachments.
- Saving replaces the message, removes the previous answer, rewinds the JSONL
  session and the seahorse SQLite context, and regenerates the answer.
- Attachment add/remove is supported in the edit dialog up to the usual limit.
- Only the last user message is editable.

## [0.1.62.4] - 2026-11-27

### Fixed
- Regenerate now rewinds the `seahorse` SQLite context store, not only the JSONL
  session. The previous answer is removed from the model's assembled history.
- The old summary is cleared during the rewind.
- Regression test: ingest a good turn and a bad answer, rewind, and verify the
  bad answer is absent from the assembled context.

## [0.1.62.3] - 2026-11-27

### Added
- A restart icon in the top bar while the gateway is running. It turns amber
  when a restart is required and is otherwise always available.
- Tool state changes return `restart_required` when hot reload is off. The Tools
  page shows a “Gateway restart required” toast with a **Restart now** action
  that restarts only the gateway.

## [0.1.62.2] - 2026-11-27

### Fixed
- The Tools → Tool Library switch for `send_tts` now saves its state. The tool
  state API was missing a `send_tts` case and rejected the request with
  `tool "send_tts" cannot be updated`.

## [0.1.62.1] - 2026-11-27

### Changed
- The regenerate control is now an icon in the bottom-left corner of the newest
  reply, with a hover tooltip, instead of a full-width button.

### Fixed
- Inline `</think:ID>` blocks are removed from assistant content. A draft
  followed by the closing tag and a repeated final answer now shows only the
  final text, both live and for existing sessions.

## [0.1.62] - 2026-11-27

### Added
- **Regenerate last answer:** a button below the newest reply discards the failed
  answer and re-runs the last user message. The gateway rewinds the session to
  just before that user message before generating.
- **Textual tool-call parser:** `[tool_use: name<arg_key:ID>…</tool_call:ID>`
  output from some free models is converted into a real tool call and removed
  from the visible content.
- The chat view hides leaked textual tool calls from older sessions, and the
  live stream no longer displays an in-progress tool block.

## [0.1.61] - 2026-11-27

### Added
- **Chunked read-aloud:** replies are split at sentence boundaries and played
  in sequence. The first chunk starts quickly, later chunks are prefetched, and
  Stop cancels both playback and pending synthesis.
- **Speech cache:** `~/.picoclaw/tts/cache` stores synthesized audio keyed by
  text, model, voice and speed. Entries expire after 1 hour; the folder is capped
  at 200 MB with LRU eviction. The TTS tab shows usage and can clear it.
- **Speech speed:** `voice.tts_speed` (0.5–2.0) with a slider in TTS settings.
  It applies to read-aloud, Test and play, `send_tts`, and the browser fallback.
- **Idle sidecar shutdown:** unused local TTS sidecars stop after 10 minutes
  without interrupting active requests, then restart lazily. The catalog shows
  “Installed · sleeping”.

## [0.1.60.1] - 2026-11-26

### Added
- **Language cards for Spanish and French:** `tiny-voca-es` and `tiny-voca-fr`
  are listed in Tools → Text to Speech. Selecting one and pressing Download
  installs it; nothing is installed by default.
- **Automatic eSpeak NG download:** models that declare an eSpeak front end can
  download the official eSpeak NG 1.52.0 MSI into `~/.picoclaw/tts/tools` after
  the user accepts GPL-3.0. The MSI is verified against a pinned SHA-256 digest
  and extracted per-user; no system-wide install.
- **HF link or model id:** pasting a catalog model's Hugging Face URL/id opens
  the same license and install dialog.
- The catalog reports whether eSpeak NG is managed, missing or installed.

### Changed
- The third-party manifest editor moved into a collapsed Advanced section.
- The install dialog explains the eSpeak NG download and requires a separate
  consent checkbox only when it is needed.

## [0.1.60] - 2026-11-26

### Added
- **Third-party local TTS manifest:** a versioned JSON manifest
  (`~/.picoclaw/tts/manifest.json`) can add models that use a supported front
  end. The TTS tab can edit, validate and remove it; built-in and user models
  share one schema.
- **License consent:** third-party models show source and license in the install
  dialog. The API requires `accept_license` and the registry records the
  acceptance time.
- **eSpeak front end:** the sidecar can synthesize models that declare an
  `espeak` front end. Phoneme inventory, fallback table and text rules are data
  from the manifest; model repository code is never executed.
- **Checksum verification:** third-party manifests must provide SHA-256 digests
  for the model and config files; downloads are checked before the sidecar
  starts.
- **Dependency reporting:** the catalog shows missing external tools (eSpeak NG)
  and blocks installation with a clear message.
- Spanish and French example manifests under `temp/0.1.60/` (not installed by
  default).

### Changed
- Local TTS recipes moved from Go literals to an embedded `manifest.json`.
- The sidecar version is now 3; older sidecars restart automatically.

## [0.1.59.1] - 2026-11-26

### Fixed
- Local TTS models whose model id does not contain the literal `"tts"` (such as
  `tiny-voca`) are now recognized as speech models in Tools → Text to Speech.
  The check also accepts the `picoclaw_local_tts` marker.
- The automatic TTS model scan and the “Effective provider” resolution use the
  same rule.

## [0.1.59] - 2026-11-26

### Added
- **English tiny-voca model:** the local TTS catalog now offers `n4ze3m/tiny-voca`
  (English, F2/M2 voices) alongside the Turkish Clarvia model. It installs on
  demand with its dizione phonemizer and the shared Python venv.
- **Language-aware read-aloud:** `POST /api/voice/speak` accepts a language and
  picks the installed local model for it. Turkish text uses Clarvia and English
  text uses tiny-voca; if no model supports the language, `Auto` falls back to
  the browser instead of reading with the wrong voice.
- `voice.tts_language_models` records the model installed for each language.

### Changed
- The local sidecar is now a single unified server with `clarvia` and
  `tiny-voca` adapters; existing installs are upgraded on the next use.

## [0.1.58.2] - 2026-11-26

### Fixed
- The TTS **Test and play** button now uses the model and voice currently
  selected in the form, without saving first. The override applies only to the
  test request; `config.json` is not changed.

## [0.1.58.1] - 2026-11-26

### Fixed
- Opening the Text to Speech tab no longer flashes console windows. Python
  detection commands run hidden, the result is cached for a minute, and the
  local-model query no longer refetches on browser window focus.

## [0.1.58] - 2026-11-26

### Added
- **Local TTS model manager.** Tools → Text to Speech can install the
  `clarvia-tts-tiny` Turkish model from its Hugging Face id/URL on demand. The
  model, Python venv and sidecar live under `~/.picoclaw/tts`; the release ZIP
  does not grow.
- **Python consent.** PicoClaw detects Python 3.10+ with pip/venv and asks
  before creating an environment or downloading a model. If Python is missing,
  the UI links to python.org instead of installing silently.
- **Local sidecar.** A small OpenAI-compatible `/v1/audio/speech` server is
  started on 127.0.0.1, lazily when the model is first used, with a random
  port/token, logs, and process-tree cleanup.
- **Voices.** The 10 Clarvia voices are listed in TTS settings and saved per
  model (`voice.tts_voices`). The selected voice is used by both read-aloud and
  `send_tts`.
- Automatic model entry: installing a local model adds an OpenAI-compatible
  model entry, selects it when no TTS model is configured, and restarts the
  gateway.

### Changed
- Local TTS models are resolved through a curated catalog. Unknown URLs are
  rejected by default; no arbitrary repository code is executed.

## [0.1.57] - 2026-11-26

### Added
- `POST /api/voice/speak` synthesizes arbitrary assistant text for the WebUI
  read-aloud button.
- Read-aloud settings: engine (`Auto` / PicoClaw TTS model / browser), language
  auto-detection on/off, and a manual Turkish/English override.
- When a TTS model is configured, read-aloud uses it; otherwise, and on failure
  in `Auto` mode, it falls back to the browser voice.

### Changed
- Read-aloud no longer depends on the `send_tts` agent tool; reading a reply is
  a separate action.
- The browser voice section is explicitly the fallback voice.

## [0.1.56] - 2026-11-26

### Fixed
- Read-aloud now detects the language of the message before falling back to
  the browser language. Turkish text is read with a Turkish voice (or at least
  tagged `tr-TR`) even when no speech voice was selected in TTS settings.
- When no voice is installed for the detected language, the utterance still
  carries that language instead of silently using the browser's English
  default.
- The TTS "Test and play" sample follows the selected/browser voice language
  instead of always sending the English sentence.

## [0.1.55] - 2026-11-24

### Fixed
- `thinking_level: "off"` now works on self-hosted OpenAI-compatible Qwen
  endpoints. For loopback/private API bases (llama.cpp, vLLM, LM Studio,
  Ollama and generic OpenAI-compatible providers) PicoClaw sends
  `chat_template_kwargs.enable_thinking = false` instead of a top-level
  `thinking` field the server ignores. Existing `chat_template_kwargs` keys
  configured through `extra_body` are preserved.
- Public/unknown OpenAI-compatible endpoints keep the previous behavior; no
  extra body fields are sent to them.

## [0.1.54] - 2026-11-24

### Removed
- The streaming reasoning-loop detector and its early stream cut.
- The one-shot recovery retry and its "previous attempt got stuck" note.
- The automatic retry for `finish_reason=length` with empty content.

### Kept
- `web_fetch` browser navigation headers, HTTP/2 and the explicit blocked-site
  error from 0.1.53.
- The 0.1.52 profile-agent changes (neutral identity, catalog-only
  `picoclaw-agent`, safer import tool defaults).

## [0.1.53] - 2026-11-24

### Added
- `web_fetch` sends standard browser navigation headers (`Accept`,
  `Accept-Language`, `Upgrade-Insecure-Requests`, `Sec-Fetch-*`) and enables
  HTTP/2 for page fetches. Cloudflare-protected pages such as Britannica and
  GameSpot now return their content instead of a 403 challenge.
- Blocked pages return an explicit error ("Site protection blocked the
  request...") instead of a successful empty result. This applies to both
  `plaintext` and `markdown` output.
- Streaming reasoning is checked for repetition loops. A detected loop cuts the
  stream and retries the turn once with a short "answer directly" note.
- A response that hits the output limit with no content (`finish_reason=length`)
  gets the same single recovery retry.

### Changed
- Recovery is limited to one attempt per turn; if it still fails, the user gets
  a clear message instead of the generic provider error.

## [0.1.52] - 2026-11-24

### Added
- `GET /api/agents/{id}/prompt-size` returns a read-only breakdown of the
  system prompt (identity, workspace files, skill catalog, active skills) with
  the same token heuristic as the context meter.
- The profile import dialog reads the tools and skills declared in the
  profile's `AGENT.md` and preselects them, with a warning for high-impact
  tools.

### Changed
- Agents that own a workspace (every agent except the default Pico/main agent)
  now get a neutral kernel identity line instead of "You are picoclaw, a
  helpful AI assistant". Product header, workspace layout and rules are
  unchanged.
- Those agents only see their assigned skills plus `picoclaw-agent` in the
  skill catalog. The `picoclaw-agent` body is no longer injected into their
  prompt; it stays in the catalog and can still be forced with
  `/use picoclaw-agent`.
- Importing a new profile without its own tool list now applies a safe
  baseline (file read/write, web search/fetch, message) instead of granting
  every globally enabled tool. An explicit profile list always wins.

### Fixed
- Re-importing a profile no longer overwrites its tool budget with all
  enabled tools before the user can review it.

## [0.1.51] - 2026-11-24

### Added
- Agents can be exported as a ZIP bundle (`manifest.json`, `agent.json`,
  `README.txt`, `workspace/...`) and imported into another PicoClaw or harness.
- The Agents page has an Export action and an Import agent action.

### Changed
- Deleting an agent now permanently deletes its managed workspace (sessions,
  profiles, memory, screenshots and every other file) after an explicit
  confirmation. Routing rules and subagent references are cleaned up.
- A custom workspace outside the managed agents folder is removed from config
  but left on disk, with a warning in the response.

### Security
- Agent bundle import limits ZIP size, entry count and extracted size, rejects
  path traversal and symlinks, and de-duplicates agent IDs.

## [0.1.50] - 2026-11-23

### Added
- `web_fetch` supports `offset` and returns `total_chars` plus `next_offset`
  when a response is truncated, so the agent can read the rest of a long page.

### Changed
- `web_fetch` now extracts the main content instead of stripping every tag. It
  selects `#mw-content-text`, `article`, `main`, `[role=main]` or `#content`,
  removes navigation, site headers, footers, asides, forms, hidden nodes and
  common chrome, keeps article headers, and prepends the page title. A 500
  character / 20% safety net falls back to the old extractor.
- The markdown output path uses the same cleaned content root.

## [0.1.49] - 2026-11-22

### Changed
- The context meter now counts the skills that `AGENT.md` or the agent config
  injects on every turn, so `Used` and `/context` match the real prompt instead
  of under-reporting by thousands of tokens. `/context` shows the system/skill
  split and the input budget; the ring tooltip shows the skill share.
- Context usage is pushed while a turn runs: with each tool-call message and
  again after each tool batch, so the context ring moves before the turn ends.

## [0.1.48] - 2026-11-22

### Changed
- DuckDuckGo requests are spaced by two seconds through a process-wide gate.
  A request that would wait longer than two seconds skips DuckDuckGo and falls
  through to the next provider instead of stalling the turn.
- A DuckDuckGo 202, 403 or 429 response, or a challenge page, is reported as a
  block, logged with the status, and skipped for 60 seconds.

### Fixed
- DuckDuckGo result URLs are unwrapped through the `uddg` parameter, so the
  `&rut=...` tracking tail no longer leaks into results and citations.
- DuckDuckGo titles and snippets are parsed per result block instead of being
  paired by index, so ads and uneven blocks cannot shift the snippets.

## [0.1.47] - 2026-11-22

### Changed
- `web_fetch` caps extracted text with `tools.web.fetch_max_chars` (default
  12,000). A larger `maxChars` request from the model is clamped, so one page
  cannot dominate the prompt.
- `web_search` caps each provider response with `tools.web.search_max_chars`
  (default 12,000) and marks the cut at a line boundary.
- Tavily now defaults to `search_depth: basic` (1 credit instead of 2),
  `chunks_per_source: 1` and a 600-character content clamp. All three are
  configurable. Credit usage is logged when Tavily reports it.

## [0.1.46] - 2026-11-22

### Added
- `web_search` tries providers in order instead of picking one: free providers
  first (DuckDuckGo, SearXNG, Sogou), then paid ones (Tavily, Brave, Kagi,
  Perplexity, Gemini, Baidu, GLM). A provider error or an empty result moves on to
  the next ready provider. An explicitly selected provider stays strict.

### Fixed
- Browser launches no longer inherit the Windows `__COMPAT_LAYER` compatibility
  shim. When Windows started PicoClaw under `DetectorsAppHealth`, Chromium exited
  immediately with code 0 and the tool reported `Auto-launch failed: Chrome
  exited early`; the agent-browser child now runs with that variable removed.
- The browser permission dialog no longer reopens the request that was just
  answered. A poll response that started before the answer could put the same
  request back on screen, so the second answer failed with "expired or already
  answered". Answers are now deduplicated in the UI, and the gateway treats a
  repeated answer for the same request as the same decision.
- The generated browser action policy allowed neither `press` nor `back`, so
  keyboard keys (`Enter`, `Tab`, ...) and Back failed with "denied by policy".

## [0.1.45] - 2026-11-21

### Added
- Profile import can choose a tools allowlist; the selection is written to the
  `AGENT.md` frontmatter.
- The import preview estimates how many prompt tokens the selected skills add
  per turn.

### Changed
- Imported profiles start with only the locked runtime skill instead of every
  workspace skill.
- On import, `name`, `description`, `emoji`, `skills` and `tools` are merged into
  `AGENT.md` frontmatter. `IDENTITY.md` is read as a metadata fallback only and
  is no longer copied to the agent workspace.

### Fixed
- Remaining mojibake in `config.go` comments and messages. Adds
  `scripts/check-encoding.ps1` and `.editorconfig` to prevent recurrence.

## [0.1.44] - 2026-11-20

### Fixed
- The chat Stop button stays visible while a turn is running. Typing in the
  composer switches back to Send so an inter-message can still be sent.

### Documentation
- README refreshed for 0.1.44 and the current feature set.

## [0.1.43] - 2026-11-20

### Added
- Per-model max output tokens override (Models → Advanced). It falls back to
  the global `agents.defaults.max_tokens` when left empty.

### Fixed
- Context trimming no longer drops the whole conversation when the prompt
  exceeds the window: the summary and the last two turns are kept.
- A turn that still does not fit now fails with a clear message instead of
  calling the model with an empty history. Trimming older messages also shows
  a short notice in the chat.
- Model add/edit reports when a gateway restart is required and offers a
  "Restart now" action.
- Context-window detection no longer caches failed probes, and the fallback
  heuristic no longer follows a model's output limit.

## [0.1.42] - 2026-11-18

### Added
- Default browser allowlist for research domains (Wikipedia, Stanford
  Encyclopedia of Philosophy, Britannica, archive.org, Project Gutenberg).
  The `ask` permission policy stays in effect.

## [0.1.41] - 2026-11-18

### Added
- Stop button in the chat composer that aborts the active turn.
- Seahorse session memory: `short_grep` / `short_expand` tools and a session
  index, enabled through `agents.defaults.context_manager`.

## [0.1.40] - 2026-11-18

### Changed
- New model entries enable streaming output by default.

## [0.1.39] - 2026-11-18

### Fixed
- Deleting the open session from the sidebar clears the chat view and starts a
  new session for the same agent.

## [0.1.38] - 2026-11-17

### Fixed
- Firewall status also recognizes Windows program rules, avoiding a false
  "no rule" state.

## [0.1.37] - 2026-11-17

### Fixed
- Firewall status and helper calls no longer open a console window; firewall
  status is cached for 30 seconds.

## [0.1.36] - 2026-11-17

### Fixed
- Launcher helper processes are created without a console window.

## [0.1.35] - 2026-11-17

### Fixed
- Gateway PID checks no longer spawn PowerShell, removing a periodic console
  flash.
- Mobile chat header no longer overflows; new chat and incognito collapse into
  a menu on small screens.

## [0.1.34] - 2026-11-17

### Fixed
- Launcher retries binding for up to eight seconds during a restart so the
  replacement process can take over the port.

## [0.1.33] - 2026-11-17

### Added
- Launcher settings report `restart_required` and expose a restart action.
- Windows Firewall card with allow/remove actions (UAC).

## [0.1.32] - 2026-11-17

### Fixed
- Read-aloud text strips emoji and symbol glyphs while keeping language
  characters.

## [0.1.31] - 2026-11-17

### Fixed
- Read-aloud prefers the browser language and offers a voice picker.

## [0.1.30] - 2026-11-17

### Added
- Read assistant replies aloud with the browser speech engine (no server
  setup).
- TTS settings list only models that can speak.

## [0.1.29] - 2026-11-17

### Added
- Text to Speech settings tab (model selection, test and play) and an audio
  player for audio attachments.

## [0.1.28] - 2026-11-17

### Fixed
- Browser `ask` policy can be enabled without a site list; only `deny` with an
  empty list is rejected, and the real error is shown in the UI.

> 0.1.28 and 0.1.29 share the same commit and tag.
