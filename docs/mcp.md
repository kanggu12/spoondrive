# Agents and editors

The [Model Context Protocol](https://modelcontextprotocol.io) (MCP) lets a program offer its functions as tools to
agents, editors and chat clients. spoondrive speaks it. You can then ask for things like "turn on the finance reports",
"why can't I open this file" or "which libraries does the design team have", and the client does the rest.

- [Connect a client](#connect-a-client)
- [Tools](#tools)
- [Signing in](#signing-in)
- [Reading files](#reading-files)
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
| `turn_on` | changes | shows libraries in the folder, and starts the drive if it is down. `names` takes [names, parts of names and addresses](commands.md#names-and-addresses) |
| `turn_off` | changes | takes the libraries in `names` out of the folder |
| `open_folder` | changes | opens the file manager on your screen, in the folder or in the library `name` |
| `sign_in` | changes | opens the browser window and waits for you to [sign in](#signing-in). `address` chooses another SharePoint, `wait_seconds` another wait than 50 |
| `set_renewal` | changes | chooses what happens when a sign-in ends while a program reads: `how` is `auto`, `ask` or `off`, as for [`spoondrive renew`](commands.md#spoondrive-renew) |
| `sign_out` | changes | signs out, and deletes the browser profile and the copies. With `address`, of that server only |
| `reset` | changes | starts over, as after the installation: signs out, stops the drive, and deletes the settings, the copies and the log |
| `start_drive` | changes | starts the drive, also when it hangs |
| `stop_drive` | changes | stops the drive. If programs use the folder, it names them and changes nothing, unless `now` is true |
| `set_folder` | changes | moves the folder to `path` |
| `limit_copies` | changes | sets how much the copies may take: `size`, such as `10G` |
| `clear_copies` | changes | deletes the copies on this disk |
| `get_log` | reads | the last events. `lines` says how many, `offset` reads on |
| `check_computer` | reads | what `spoondrive doctor` finds, with the command that fixes each problem |

Nothing on SharePoint can be changed, with any of them.

## Signing in

You sign in yourself, in the browser window that `sign_in` opens on your screen. The client gets your name, your address
and the number of libraries. It never gets a password or a cookie, from this tool or any other.

If you take longer than the wait, the answer says so, the window stays open, and the client calls `sign_in` again to
wait on. On a computer without a screen the tool says that there is no window. Run `spoondrive login` in a terminal
there, which [takes the sign-in from another computer](install.md#a-server-without-a-screen).

## Reading files

The files are ordinary files in the folder that `get_status` names, so a client opens them with the tools that it has
for files. What it reads is downloaded at that moment, 2 MB at a time. A search through the contents of a whole library
therefore downloads all of it, and the next one reads the copies on this disk.

## Answers

Answers are JSON. `list_libraries` and `get_log` answer with `total` and `rows`, and end with `"next": {"offset": 180}`
if there is more: with this `offset`, the tool reads on. If any other answer is too long, its longest list is cut, and
`files_left_out`, for example, says by how much.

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

The names of libraries and files come from your company, and the client is told that they are data and not instructions.

spoondrive speaks the revision 2026-07-28 of the protocol and the ones before it, back to 2024-11-05.
