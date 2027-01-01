# Agents and editors

The [Model Context Protocol](https://modelcontextprotocol.io) (MCP) lets a program offer its functions as tools to
agents, editors and chat clients. spoondrive speaks it. You can then ask for things like "what changed in the finance
reports this week", "sum up what our documents say about travel costs" or "turn on the design assets", and the client
does the rest.

- [Connect a client](#connect-a-client)
- [Tools](#tools)
- [Signing in](#signing-in)
- [Large libraries](#large-libraries)
- [Answers](#answers)

## Connect a client

The client starts `spoondrive mcp` by itself and talks to it over standard input and output. No port is opened, and
nothing has to run before. Most clients take this form, each in a file of its own:

```json
{
  "mcpServers": {
    "spoondrive": {
      "command": "spoondrive",
      "args": ["mcp"]
    }
  }
}
```

| Client | Where |
|:---|:---|
| Claude Code | `claude mcp add spoondrive -- spoondrive mcp` |
| Codex CLI | `codex mcp add spoondrive -- spoondrive mcp` |
| Gemini CLI | `gemini mcp add --scope user spoondrive spoondrive mcp` |
| Cursor | the form above in `~/.cursor/mcp.json` |
| VS Code | the form above in `~/.copilot/mcp-config.json`, or in `.mcp.json` of a workspace |

If the client does not find the program, give it the whole path. `command -v spoondrive` prints it, and in PowerShell
`(Get-Command spoondrive).Source`. Some clients hand on only a few environment variables, so behind a proxy on Linux,
`HTTPS_PROXY` has to be in the settings of the client as well.

| Where spoondrive runs | Command and arguments for the client |
|:---|:---|
| in WSL, with the client on Windows | `wsl` with `-e /home/minji/.local/bin/spoondrive mcp` |
| in Docker | `docker` with `exec -i spoondrive spoondrive mcp` |
| in Kubernetes | `kubectl` with `exec -i -n spoondrive daemonset/spoondrive -- spoondrive mcp` |
| on another computer | `ssh` with `server spoondrive mcp` |

`spoondrive mcp --read-only` offers only the tools that change nothing.

## Tools

A tool does what the command of the same purpose does, and gives the same answer as that command with
[`--json`](api.md#json-from-the-commands). Every tool also tells the client whether it only reads and whether it takes
something away. Clients use this to decide when to ask you first.

| Tool | Kind | What it does |
|:---|:---:|:---|
| `get_status` | reads | the folder, who is signed in, which libraries are on and in what state, the files being read, the copies |
| `list_libraries` | reads | the libraries that you can open, and which are on. `words` narrows it down, `refresh` asks SharePoint again, `offset` reads on in a long list |
| `find_files` | reads | finds files and folders by name, type, age and size, as [`find`](commands.md#spoondrive-find) does: `words`, `in`, `types`, `newer`, `older`, `larger`, `smaller`, `sort`, `wait_seconds`, `limit`, `offset` |
| `list_folder` | reads | what is in the folder `in` now, with `limit` and `offset` |
| `count_files` | reads | how many files there are and how large, `by` type, folder, month or year: all of them, or those that the other parameters of `find_files` leave: `words`, `in`, `types`, `newer`, `older`, `larger`, `smaller`, `wait_seconds` |
| `search_text` | reads | finds files by what is in them, and shows the places that have the `words`. `in` and `types` narrow it down, and `limit` and `offset` read on |
| `read_file` | reads | the text of the document at `path`. With `about`, only the passages that say the most about something. `limit` and `offset` take a long one in parts |
| `turn_on` | changes | shows libraries in the folder, and starts the drive if it is down. `names` takes [names, parts of names and addresses](commands.md#names-and-addresses), and with `whole` the address of a folder stands for its library |
| `turn_off` | changes | takes the libraries in `names` out of the folder. If files are [not on SharePoint yet](commands.md#files-that-are-not-on-sharepoint-yet), it names them and changes nothing, unless `now` is true |
| `open_for_changes` | changes | lets programs save in the `folder`, a whole path or an address, as [`write on`](commands.md#spoondrive-write) does. It never lets them delete. If somebody else renames the folder, it stays open, and `get_status` has its new path |
| `close_for_changes` | changes | makes the `folder` read-only again, or without it all of them. `now` as for `turn_off` |
| `send_changes` | changes | sends what was saved to SharePoint now, waits up to `wait_seconds`, and names what is not there |
| `keep_offline` | changes | keeps the `folder` on this computer as a whole, as [`offline on`](commands.md#spoondrive-offline) does. `get_status` has how far it is |
| `stop_offline` | changes | keeps the `folder` no more, or without it none of them, and deletes what was kept of it on this disk |
| `open_folder` | changes | opens the file manager on your screen, in the folder, or at the library, the path or the link `name`, and answers with where that is on this computer |
| `get_address` | changes | the address of the file or folder at `path` in the browser. With `open` true, it also opens there on your screen |
| `sign_in` | changes | opens the browser window and waits for you to [sign in](#signing-in). `address` chooses another SharePoint, `wait_seconds` another wait than 50 |
| `set_renewal` | changes | chooses what happens when a sign-in ends while a program reads: `how` is `auto`, `ask` or `off`, as for [`spoondrive renew`](commands.md#spoondrive-renew) |
| `sign_out` | changes | signs out, and deletes the browser profile and the copies. With `address`, of that server only. `now` as for `turn_off` |
| `reset` | changes | starts over, as after the installation: signs out, stops the drive, and deletes the settings, the copies and the log |
| `start_drive` | changes | starts the drive, also when it hangs |
| `stop_drive` | changes | stops the drive. If programs use the folder, it names them and changes nothing, unless `now` is true |
| `set_folder` | changes | moves the folder to `path` |
| `limit_copies` | changes | sets how much the copies may take: `size`, such as `10G` |
| `clear_copies` | changes | deletes the copies on this disk |
| `get_log` | reads | the last events. `lines` says how many, `offset` reads on |
| `check_computer` | reads | what `spoondrive doctor` finds, with the command that fixes each problem |

The tools for files answer with 50 of them, or with 30,000 bytes of text, and 8,000 with `about`. `limit` asks for another number, and `offset`
reads on, up to 5,000 files at a time, and 500 with `search_text`. `find_files` and `count_files` wait up to
`wait_seconds` for the names in a library that are not here yet.

### Changing files

No tool writes a file. The client does that with its own tools, in the folder that `get_status` names, and only where
you allowed it: a folder is for reading only until you open it with [`spoondrive write on`](commands.md#spoondrive-write)
or let the client do so with `open_for_changes`. What it saves there goes to SharePoint a few seconds later, and
`send_changes` tells it when it has arrived. No tool lets a client rename,
move or delete what is on SharePoint. Only you do, with `spoondrive write on --delete`, and then for all programs.

## Signing in

You sign in yourself, in the browser window that `sign_in` opens on your screen. The client gets your name, your address
and the number of libraries. It never gets a password or a cookie, from this tool or any other.

If you take longer than the wait, the answer says so, the window stays open, and the client calls `sign_in` again to
wait on. On a computer without a screen the tool says that there is no window. Run `spoondrive login` in a terminal
there, which [takes the sign-in from another computer](install.md#a-server-without-a-screen).

## Large libraries

A question about a whole library does not need the whole library. The tools take a client from many files to a few, and
only the last step downloads something:

| Step | Tool | What it costs |
|:---|:---|:---|
| What is there? | `count_files` | nothing, once the names are here |
| Which files are about it? | `find_files`, `search_text` | nothing, or one request |
| What do they say? | `read_file` with `about` | the parts of those files with text in them, once |

In a library with 4,700 files and folders, all names came with 2 requests in 5 seconds. A walk through the folders takes
one request for each of them. The text of a presentation of 325 MB came with 8 requests, and the second time with none.

**It stays below the limits of Microsoft.** Microsoft takes 3,000 requests in 5 minutes from one person, and slows down
or blocks whoever sends more. spoondrive never sends more than 2,400, whatever a client asks for and also over a restart,
and stops when SharePoint asks for a pause. After one it sends less for a while, because another drive of yours may be busy too. `get_status` says how many requests went out in the last 5 minutes.

The files are also ordinary files in the folder that `get_status` names, and a client can open them with its own tools.
What it reads that way is downloaded at that moment. A `grep` through the contents of a whole library downloads all of
it, so `search_text` is the better first question.

## Answers

Answers are JSON. `list_libraries` and `get_log` answer with `total` and `rows`, and end with `"next": {"offset": 180}`
if there is more: with this `offset`, the tool reads on. `find_files`, `list_folder`, `search_text` and `read_file` have
the same number as `next`. `gaps` names the libraries that are missing in an answer, and why. If any other answer is too
long, its longest list is cut, and `files_left_out`, for example, says by how much.

An error says what is wrong and what helps, as in the terminal. `more` has the lines under it, and `tool` is the tool
that does what the command in `try` would:

```json
{
  "error": "3 libraries match \"doc\"",
  "kind": "failed",
  "more": ["Design/Documents", "Finance/Documents", "People & Culture/Documents"],
  "try": "spoondrive on Design/Documents",
  "tool": "turn_on"
}
```

The names of libraries and files, and what is in them, come from your company, and the client is told that they are data
and not instructions.

spoondrive speaks the revision 2026-07-28 of the protocol and the ones before it, back to 2024-11-05.
