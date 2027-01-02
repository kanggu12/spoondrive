# Scripts and programs

Everything that you can do with a command, a program can do too:

| Way | Good for |
|:---|:---|
| [`--json`](#json-from-the-commands) after a command | scripts, and agents that have a shell |
| [HTTP on a Unix socket](#http-on-a-unix-socket) | programs that ask often, such as a status bar or a dashboard |
| [MCP](mcp.md) | agents, editors and chat clients |

All three run the same code, take the same names and addresses, and give the same answers.

## JSON from the commands

```
$ spoondrive on finance/doc --json
[
  {
    "name": "Finance/Documents",
    "host": "https://contoso.sharepoint.com",
    "web": "/sites/finance",
    "root": "/sites/finance/Shared Documents",
    "folder": "/home/minji/SharePoint/Finance/Documents"
  }
]
```

The answer goes to standard output, in one piece and with nothing else. All commands take `--json` except `run`,
`completion` and `mcp`.

| Command | Answer |
|:---|:---|
| `login` | `host`, `name`, `email`, and the number of `libraries`, if it is known. With `--copy`, without the last |
| `logout` | the `hosts` that you were signed in to, and how many `bytes` of copies were deleted |
| `reset` | `hosts` and `bytes`, the same. It needs `--yes` |
| `ls` | a list of libraries: `name`, `host`, `web`, `root`, when somebody `changed` something there last, when you `edited` something there, and whether it is `on`. If a change was long ago, its field is not there |
| `on`, `off` | the libraries that were turned on or off, with the `folder` of each |
| `write`, `write on`, `write off` | the folders that are open for changes: `path`, the `folder` on this computer, and whether programs can also rename, move and `delete` there, and how many files in it are `unsent`. `now` is there only if somebody else has moved the folder, and is the path that it has now |
| `offline`, `offline on`, `offline off` | the folders that are kept on this computer as a whole, as in [the status](#the-status), and the `folder` of each on this computer |
| `send` | what is `unsent`: [the same list](#the-status) as in the status, and empty if SharePoint has everything. It exits with 1 if not. `moved` is there if files waited in a folder that is closed: their new places in `files`, and in `failed` why some could not be moved |
| `status`, `up` | [the status](#the-status) |
| `down` | `running`, which is `false`, and how many files are `unsent`, if there are any |
| `find`, `find --here`, `search` | [the files](#files) |
| `find --count-by` | the number of `files` and `folders`, their `bytes`, and the `groups`, each with `name`, `files` and `bytes` |
| `read` | [the text](#files) |
| `open` | the path of the `folder`, that of the `file` in it if it is a file, and whether it was `opened` in a file manager. Without a screen, a link gives the paths all the same |
| `folder` | the path of the `folder` |
| `tray` | whether the icon is `on` |
| `web` | the `path` of the file or folder, its `address` in the browser, and whether it was `opened` there |
| `cache`, `cache size` | the `folder` of the copies, how many `bytes` they have, and their `limit` |
| `cache clear` | how many `bytes` were deleted |
| `renew` | `renew`, which is `auto`, `ask` or `off` |
| `log` | a list of events: `at` and `text` |
| `doctor` | a list of checks: `name`, `ok`, `note`, and `fix` if something is wrong. It exits with 1 if there is a problem |
| `help` | the commands with their options. `help on` describes one |
| `version` | `version`, `commit` and `date` |

Sizes are in bytes, and times are in the form `2026-12-19T14:02:00Z`.

### The status

```json
{
  "version": "0.18.1",
  "commit": "cc50b07",
  "running": true,
  "since": "2026-12-27T08:51:08Z",
  "folder": "/home/minji/SharePoint",
  "socket": "/run/user/1000/spoondrive/socket",
  "accounts": [
    {
      "host": "https://contoso.sharepoint.com",
      "name": "Minji Kim",
      "email": "minji@contoso.com",
      "state": "ok",
      "requests": 212,
      "requests_allowed": 2400
    }
  ],
  "libraries": [
    {
      "name": "Design/Assets",
      "folder": "/home/minji/SharePoint/Design/Assets",
      "host": "https://contoso.sharepoint.com",
      "state": "reading",
      "pace": {
        "speed": 6291456,
        "last": "2026-12-27T09:12:41Z",
        "from_server": 12582912,
        "from_pc": 0
      },
      "files": [
        {
          "path": "film.mp4",
          "size": 31457280,
          "parts": "111111000000000",
          "have": 12582912,
          "received": 12582912,
          "programs": ["mpv"],
          "last": "2026-12-27T09:12:41Z"
        }
      ],
      "write": ["Design/Assets/Drafts"],
      "delete": [],
      "changes": [
        {
          "path": "Drafts/poster.psd",
          "size": 73400320,
          "state": "sending",
          "sent": 33554432,
          "since": "2026-12-27T09:12:30Z"
        }
      ]
    }
  ],
  "copies": {
    "folder": "/home/minji/.cache/spoondrive/copies",
    "bytes": 123731968,
    "limit": 5368709120
  },
  "renew": "auto"
}
```

| Field | What it is |
|:---|:---|
| `state` of an account | `ok`, `signed out`, `offline`, `waiting` or `checking`. While it is `waiting`, `wait` has the seconds that are left |
| `requests` | how many requests went to this server in the last 5 minutes, and `requests_allowed` how many spoondrive lets through in that time: 2,400, and fewer for a while after SharePoint has asked for a pause. Microsoft takes 3,000 |
| `state` of a library | `on`, `reading`, `no access`, `not there` or `down`, or the state of its account if that is not `ok`: [what they mean](commands.md#spoondrive-status) |
| `pace` | the `speed` in bytes per second, and how many bytes came from the server and from this disk since the start |
| `parts` | a 1 or a 0 for each 2 MB of the file, in order: was it read? |
| `have`, `received` | how many bytes of the file were read, and how many of them came from the server |
| `write` | the folders of the library that are [open for changes](commands.md#spoondrive-write), under the names that they have now. If somebody else renames one, its path here is another one from then on |
| `moved` | the folders in `write` that somebody else has moved, each with the path that it has now. What is saved in them waits until that path is open for changes. If there are none, it is not there |
| `taken` | the folders in `moved` whose name another folder has by now. That one is open for changes, and something still waits that was saved in the one before. If there are none, it is not there |
| `looking` | the folders in `write` of which the drive is still asking SharePoint whether they are where they were, as for a moment after a start. If there are none, it is not there |
| `delete` | those folders, or parts of them, in which programs can also rename, move and delete |
| `offline` | the folders of the library that are [kept on this computer](commands.md#spoondrive-offline) as a whole: `path`, `state`, how many `files` and `bytes` are in it, how many of them are here in `files_here` and `bytes_here`, and when that was `checked`. `state` is `counting`, `coming`, `here`, `waiting`, `full` or `gone`, and `why` says what it waits for. If there are none, the list is empty |
| `changes` | what is not on SharePoint yet. `state` is `waiting`, `sending`, or `refused` if SharePoint does not take it. `why` says what went wrong the last time, and `open` is `true` while a program still writes to the file |
| `stuck` | files of libraries that are off, or were, and that could not be moved to `~/spoondrive-unsent`, in the same form as `changes`. A `path` begins with the name of the library here |
| `conflicts` | files that somebody else changed at the same time: `path`, `yours` with the path of your version beside it, and `since`. Without any, it is not there |
| `renew` | what happens when a sign-in ends: [`auto`, `ask` or `off`](commands.md#spoondrive-renew) |
| `ending` | `true` while somebody takes the drive down. It still answers then, and its folder can be gone already. Otherwise it is not there |
| `never_delete` | `true` if the drive was started with `--never-delete`. Otherwise it is not there |
| `braked` | when deleting was turned off because [too much was deleted at once](commands.md#spoondrive-write). Otherwise it is not there. `braked_in` is the folder |
| `missing` | the libraries that `spoondrive run` was started with and that are not on yet, and its folder for changes if that is not open |

### Files

```
$ spoondrive find budget --json -n 1
{
  "folder": "/home/minji/SharePoint",
  "total": 2,
  "files": [
    {
      "path": "Finance/Documents/2026 budget.xlsx",
      "type": "xlsx",
      "size": 92274688,
      "modified": "2026-12-19T14:02:00Z",
      "state": "part"
    }
  ],
  "next": 1
}
```

| Field | What it is |
|:---|:---|
| `folder` | where the libraries are on this computer. A `path` goes on from there, and every command takes it as it is |
| `total` | how many there are. `offset` is where these begin, if not at the first, and `next` the `offset` for the ones after these, if there are more |
| `type` | the ending of the name in small letters, or `folder`. An empty file has no `size` |
| `state` | whether a file is on this computer: `here`, `part` or `online`, or `waiting`, `sending` or `refused` if its last change is not on SharePoint yet. Folders have none, and neither has an answer of `search` |
| `summary` | with `search`, the places in the file that have the words |
| `skipped` | with `search`, how many results before this one are left out, as they are not in the place that was asked for. `offset` counts them |
| `gaps` | the libraries that are missing in the answer, or that may have changed since: `library` and `why`, such as `signed out`. `as_of` says how old their names are, and `done` and `of` how many of them are here while they arrive |

`find --count-by` answers with the number of `files`, their `bytes`, and in how many `folders` they are. `groups` has the
same for each type, folder, month or year. There are at most 1,000 of them, and `more_groups` says how many are left out.

`read` answers with the file and its `text`. `length` is how many bytes of text there are in all, and `next` the
`offset` where this answer ended. With `--about` there are `passages` instead, each with its `offset` and `text`, and
none if nothing in the document is about the words. `cut` is `true` if there is more text in the document than this: at
most 8 MB are taken out, and a part of a damaged file may be missing.

### Errors

An error is JSON as well. It goes to standard error, and standard output stays empty unless a part was done.

```
$ spoondrive on doc --json
{
  "error": "3 libraries match \"doc\"",
  "kind": "failed",
  "more": [
    "Design/Documents",
    "Finance/Documents",
    "People & Culture/Documents"
  ],
  "try": "spoondrive on Design/Documents"
}
```

| `kind` | Exit code | HTTP status | What it means |
|:---|:---:|:---:|:---|
| `failed` | 1 | 422 | it did not work, and `error` says why |
| `usage` | 2 | 400 or 404 | the command or the request was wrong |
| `sign-in` | 3 | 401 | somebody has to sign in first |
| `running` | 4 | | `run` found that the drive is already up |

`more` has details, such as the names that match. `addresses` has those of the libraries in `more`, when the address of a site was
given that has several. `try` is a command that helps. `notes` is there if something has to be
said beside it, mostly that the list of libraries is an old one because SharePoint did not answer. If the command worked
all the same, standard error has `{"notes": [...]}`.

## HTTP on a Unix socket

While the drive is up, it answers HTTP on a socket that only you can open. `spoondrive status --json` says where it is.

```sh
socket=$(spoondrive status --json | jq -r .socket)

curl --unix-socket "$socket" http://localhost/api
curl --unix-socket "$socket" http://localhost/api/status
curl --unix-socket "$socket" -d names=finance/doc -d names=design/assets http://localhost/api/on
curl --unix-socket "$socket" -X POST 'http://localhost/api/off?names=design/assets'
```

Windows 10 and 11 have such sockets as well, and the `curl.exe` that comes with them can use them:

```powershell
$socket = (spoondrive status --json | ConvertFrom-Json).socket
curl.exe --unix-socket $socket http://localhost/api/status
```

| Request | Parameters | What it does |
|:---|:---|:---|
| `GET /api/status` | | [the status](#the-status), without asking SharePoint |
| `GET /api/libraries` | `words`, `refresh` | the libraries that you can open |
| `GET /api/files` | `words`, `in`, `types`, `newer`, `older`, `larger`, `smaller`, `sort`, `limit`, `offset`, `wait_seconds` | [files](#files) by name, type, age and size, as with [`find`](commands.md#spoondrive-find) |
| `GET /api/folder` | `in`, `limit`, `offset` | what is in a folder now |
| `GET /api/count` | `by`, `words`, `in`, `types`, `newer`, `older`, `larger`, `smaller`, `wait_seconds` | how many files there are and how large, by `type`, `folder`, `month` or `year` |
| `GET /api/search` | `words`, `in`, `types`, `limit`, `offset` | files by what is in them |
| `GET /api/text` | `path`, `about`, `limit`, `offset` | the text of a document |
| `GET /api/address` | `path` | where a browser shows a file, a folder, a library or a site: its `path` and `address`, as with [`web`](commands.md#spoondrive-web). It opens nothing. A file that is not on SharePoint yet is an error |
| `GET /api/path` | `address` | where the folder has what an address of SharePoint leads to, also a link that somebody has shared: its `path`, the same on this computer as `at`, and `is_folder` |
| `POST /api/on` | `names`, `whole` | show libraries in the folder. With `whole` the address of a folder stands for its library |
| `POST /api/off` | `names`, `now` | take libraries out |
| `POST /api/write` | `folder`, `delete` | open a folder [for changes](commands.md#spoondrive-write). With `delete=true`, programs can also rename, move and delete there. `false` takes that away. Without it, that stays as it is. For a folder that is open and has another name by now, the error says which |
| `DELETE /api/write` | `folder`, `now` | close a folder again, or without `folder` all of them. The name with which it was opened works too, as long as no other folder has that |
| `POST /api/offline` | `folder` | keep a folder [on this computer](commands.md#spoondrive-offline) as a whole. It answers before all of it is here |
| `DELETE /api/offline` | `folder` | keep it no more, or without `folder` none of them, and delete what was kept |
| `POST /api/send` | `wait_seconds` | send what was saved now, and answer when it is there. A program that still has a file open gets up to 15 seconds to close it. `unsent` lists what is not, and `moved` is there as with [`send`](#json-from-the-commands) |
| `PUT /api/copies` | `size` | limit the copies, such as `10G` |
| `PUT /api/tray` | `how` | show the icon in the taskbar of Windows, or hide it: `on` or `off`, as with [`tray`](commands.md#spoondrive-tray) |
| `DELETE /api/copies` | | delete the copies, and not what is kept with `offline` |
| `GET /api/log` | `lines` | the last events, 20 unless you say how many |
| `GET /api/doctor` | | check this computer for problems |
| `POST /api/reload` | `kept` | read the settings again, after something other than spoondrive changed them. With `kept=true` the answer comes when nothing is left on the disk of folders that are not kept with `offline` any more, which can take minutes. If that closed a folder with files that were not on SharePoint, `moved` has their new places in `files`, and in `failed` why some could not be moved |
| `PUT /api/renew` | `how` | what happens when a sign-in ends while a program reads: `auto`, `ask` or `off` |
| `DELETE /api/accounts` | `address`, `now` | sign out: of one server, or without `address` of all |
| `POST /api/stop` | `now` | stop the drive. If programs use the folder, the status is 409 and `programs` names them, unless `now` is `true` |

- **Parameters** go into the query, or for `POST` and `PUT` also into a form. For several `names`, repeat the parameter.
  An unknown one is an error, and so is an empty name or address: nothing changes then.
- **`now`** goes on even if [files are not on SharePoint yet](commands.md#files-that-are-not-on-sharepoint-yet), or with
  `stop` if programs use the folder.
- **Answers** are those of the commands. A note is in the header `Note`.
- **`GET /api`** lists all requests with their parameters, for a program that finds its way by itself.

Signing in, starting the drive and moving the folder are not here, because they need your browser or the drive to be
down. The commands do them.

In a container, `docker exec spoondrive spoondrive status --json` and all other commands work as well.

## Changes

A new release may add fields, requests and parameters, so a program has to ignore those that it does not know. If one
changes its meaning or goes away, the [changelog](../CHANGELOG.md) says so, and the minor number of the version goes up.
