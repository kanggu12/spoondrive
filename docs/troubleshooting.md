# Troubleshooting

Start with `spoondrive doctor`. It checks everything the drive needs, and prints a command for each problem. This page
explains the messages, in the order in which you may meet them.

- [Installing and starting](#installing-and-starting)
- [Signing in](#signing-in)
- [Network and proxy](#network-and-proxy)
- [Finding a library](#finding-a-library)
- [Reading files](#reading-files)
- [Saving files](#saving-files)
- [Stopping the drive](#stopping-the-drive)
- [It is slow](#it-is-slow)
- [Containers and Kubernetes](#containers-and-kubernetes)
- [Opening an issue](#opening-an-issue)

## Installing and starting

- **`spoondrive: command not found`**: the install script puts the program into `~/.local/bin`, and your shell does not
  look there. Add `export PATH="$HOME/.local/bin:$PATH"` to the startup file of your shell, such as `~/.bashrc`, and
  open a new terminal. The script prints a line that does both.
- **PowerShell does not find `spoondrive`**: a terminal that was open before the installation does not know the new
  `Path`. Open a new one.
- **"the drive needs WinFsp"**: Windows was not allowed to install the driver. Run the
  [install line](install.md#windows) again and choose Yes, or let an administrator run `winget install WinFsp.WinFsp`.
- **"another drive has the letter S:"**: something else took the letter while the drive was down. Free it, or choose
  another one: `spoondrive folder T:`.
- **"this terminal runs as an administrator, and Explorer would not see a drive that starts here"**: Windows gives each
  kind of session letters of its own. Open an ordinary terminal, and run `spoondrive` there.
- **A program that runs as an administrator does not see the drive**: that is the same the other way round. Start the
  program without those rights.
- **"fusermount3 is missing"** or **"the drive needs the package fuse3"**: install the package. The message has the
  command for your system.
- **"this system has no /dev/fuse"**: run `sudo modprobe fuse`. If that fails, the kernel was built without FUSE, as on
  some virtual servers, and spoondrive cannot run there.
- **"has files in it, and the libraries need an empty folder"**: the folder `~/SharePoint` exists and is not empty,
  perhaps from another program. Move the files away, or use another folder: `spoondrive folder ~/Online`.
- **"another version still runs"**: you installed a new version while the drive was up. `spoondrive up` starts the new
  one.
- **The drive is down after a restart of the computer**: on Windows it starts when you sign in, unless `spoondrive` is
  turned off under **Startup apps** in the settings. On Linux it starts by itself only with systemd.
  [On WSL](install.md#wsl) you may have to turn that on. Elsewhere, run `spoondrive up`, or use
  [`spoondrive run`](commands.md#spoondrive-run).

- **You want to start over**: `spoondrive reset` takes everything back to how it was after the installation.

## Signing in

- **"the sign-in needs Chrome, Edge, Chromium, Brave or Vivaldi, and none of them is installed"**: install one of them,
  or sign in [with another computer](install.md#a-server-without-a-screen). Your default browser can stay as it is.
- **"this computer has no screen for a browser window"**: over SSH this is normal. `spoondrive login` then prints a line
  for another computer. If it does not, because its input is not a terminal, pipe the sign-in into
  `spoondrive login --stdin`.
- **"… did not start"**, with the name of a browser: the message has what the browser said, and a command that starts it
  by hand, which often shows more. You can always sign in without a window instead: `spoondrive login --stdin`.
- **"whoever runs this computer has turned off what the sign-in needs in the browser"**: a company policy forbids other
  programs to control the browser. Sign in [with nothing but the browser](install.md#with-nothing-but-a-browser).
- **You are asked for your address and password although you are signed in elsewhere**: the window has a browser profile
  of its own. It keeps the sign-in, so the next time is shorter.
- **"does not accept this sign-in. It has expired, or your company lets it work only where it was made"**: the code is
  too old, or your company ties a sign-in to one computer or network. Make a new code. If that one is refused as well,
  sign in on the computer that runs the drive.
- **"there is no sign-in to SharePoint in this text"**: with **Copy as cURL**, the wrong line was copied. Open
  SharePoint first, load the page again while the Network tab is open, and copy the first line of the list.
- **You have to sign in again and again**: your company decides how long a sign-in lasts. `spoondrive log` shows when it
  expired. With [`spoondrive renew auto`](commands.md#spoondrive-renew) you are asked only when Microsoft wants to see you.
- **No notification shows up**: on Windows, look at Settings, System, Notifications, and at "Do not disturb". On Linux
  the package with `notify-send` has to be there, usually `libnotify-bin` or `libnotify`. `spoondrive log` has the reason.
- **The notification has no button**: that takes `notify-send` 0.8, and Ubuntu 22.04 has 0.7. Type `spoondrive login`.
- **"a sign-in window is open already"**: one window at a time can use the browser profile. Go on in that one, or close it.

## Network and proxy

- **"this computer does not know the certificate"**: a company proxy answers with a certificate of its own, which the
  system does not trust yet. [Behind a company proxy](install.md#behind-a-company-proxy) has the steps.
- **"the proxy … does not answer"**: the message says where the address comes from. If that is the variable
  `HTTPS_PROXY`, check it, and run `spoondrive down` and `spoondrive up` after a change, because the drive reads it when
  it starts. If it is the proxy settings of Windows, the browser uses the same ones.
- **"the proxy … wants a name and a password"**: put them into the variable `HTTPS_PROXY`:
  `http://NAME:PASSWORD@proxy.contoso.com:8080`.
- **"there is no server …, or this computer has no network"**: check the spelling of the address, then the network.
  `curl -I https://contoso.sharepoint.com` shows whether the server can be reached at all. In PowerShell it is `curl.exe`.

## Finding a library

- **`spoondrive ls` does not list it**: `ls` uses the search of SharePoint, which leaves some sites out and learns about
  new ones only after a while. Open the library in the browser and give its address to `on`:
  `spoondrive on 'https://contoso.sharepoint.com/sites/finance/...'`.
- **"3 libraries match"**: several libraries have this word in their names. The message lists them; use more of the
  name.
- **"there is no folder that you can open at …"**: the folder was moved or renamed, or your account has no access. Open
  the address in the browser to see which.
- **The folder has more files than the web shows**: the web shows a view of the library, and a view can leave files out.
  spoondrive shows all of them.

## Reading files

Programs show an error of the system when they cannot read a file. The line in `spoondrive log` says more.

| Message of the program | What happened |
|:---|:---|
| Key has expired | the sign-in expired, and [was not renewed](commands.md#spoondrive-renew). Run `spoondrive login`. The folder and the files that you read before stay |
| The remote system is not available | on the drive of Windows: SharePoint did not answer for two minutes, or the sign-in expired and [was not renewed](commands.md#spoondrive-renew). `spoondrive` shows which |
| Access is denied | on the drive of Windows: a program tried to change something in a folder that is [not open for changes](#saving-files), or to rename or delete something where [that is not on](commands.md#deleting-moving-and-renaming), or your account may see this file but not open it |
| Permission denied | the same on Linux |
| The specified network name is no longer available | on the drive of Windows: somebody saved the file while you were reading it, or another problem on the way. Open it again |
| The operation could not be completed. A retry should be performed | a program of Windows that uses the folder on WSL gets this when the sign-in expired, when SharePoint did not answer, when the file changed meanwhile, and at any other trouble on the way. Open it again. If that does not help, `spoondrive` shows why |
| Connection timed out | SharePoint did not answer for two minutes. Check the network and try again |
| No such device, or permission denied for a whole library | it was deleted on SharePoint, or you have no right to it any more. `spoondrive doctor` names it |
| Device or resource busy | a program tried to delete or move a file that somebody has open or has just saved, or that could not be sent to SharePoint first. `spoondrive log` says which |
| Stale file handle | somebody saved the file while you were reading it. Open it again to get the new version |
| Transport endpoint is not connected | the drive crashed, and there is no systemd to restart it. Run `spoondrive up` |
| Input/output error | any other problem. On Linux 6.19 and newer, the others also show up as this one if the file was already open |

- **A program hangs**: the network is down or the sign-in expired, and the program waits for up to two minutes.
  `spoondrive` shows which. If you sign in within that time, the program continues.
- **Word, Excel or another program opens the document as read-only**: its folder is [not open for changes](#saving-files).
- **An old version is shown**: a file that you open is at most 30 seconds old, but a program that has it open keeps its
  version. Close the file and open it again.
- **A window does not show what somebody else has just added**: it mostly comes within 10 to 20 seconds. It can take over
  a minute while a lot changes elsewhere in the library, and 5 minutes in a window that nobody has used for hours. If
  the drive runs in a container, read the folder again.

## Saving files

- **"Permission denied", "Access is denied", or a document that opens as read-only**: everything is for reading only until
  you open a folder with [`spoondrive write on`](commands.md#spoondrive-write). `spoondrive write` lists those that are
  open.
- **Files can be saved, and not renamed, moved or deleted**: that is a permission of its own.
  [`spoondrive write on --delete`](commands.md#deleting-moving-and-renaming) turns it on for a folder.
- **"100 files were deleted in 10 minutes"**: that is where deleting stops, in all libraries. The recycle bin of the site has
  them. `spoondrive write on --delete` with the folder turns it on again.
- **A file is back after you deleted it in Explorer**: SharePoint refused, for example because somebody has it open. The
  notification and `spoondrive log` say why.
- **A file does not show up on SharePoint**: `spoondrive` lists what is not there yet, and why. `spoondrive send` tries it
  again at once.
- **Thousands of files take long to arrive**: each needs one request, and spoondrive stays below what Microsoft takes from
  one person. The first 1,200 go out at once, and after that about 14,000 in an hour. You can go on working, and stop
  the computer: the rest follows when it is on again.
- **"Sora Lee has it open", or "somebody else has it open"**: SharePoint lets nobody change, delete or move a file that
  somebody has open in Word or Excel on the desktop. What you saved goes out when they close it. To write in it at the same
  time, both of you can open it with [`spoondrive web`](commands.md#spoondrive-web).
- **"the folder is Finance/Documents/Work/June now, and saving is not on there"**: somebody else has moved the very folder that
  you opened with `write on` into another one, where other people may see it. Press **Save there** on the notification, or
  run [`spoondrive write on`](commands.md#spoondrive-write) with the new place, and what you saved goes there. After that it
  can say "this goes there soon" for some time, for example while somebody has a document open that you have just saved
  there too.
- **"the folder is Finance/Documents/Work now, and what waits there has to go first"**: two folders changed their names, and
  something from the one that was called Work before waits for a place too. `spoondrive` says what that needs, and after that
  this goes out by itself.
- **`spoondrive write` shows a folder that you did not open**: it is the one that you opened, and somebody else has given it
  another name, or a folder above it. `spoondrive log` says when.
- **"the folder is not there any more"**: somebody else has moved or deleted it, and SharePoint does not say where it is. If
  you know the folder that it is in now, run `spoondrive write on` with that one. If there is none,
  `spoondrive write off --now` puts what you saved into `spoondrive-unsent` in your home folder.
- **"the folder was deleted, and saving is not on in the one above it"**: run `spoondrive write on` with the folder above it.
  Then the folder is there again, with what you have saved in it.
- **"nothing is at the address of Finance/Plans any more"**: you turned on a single folder by its address, and somebody has
  renamed, moved or deleted that one. `spoondrive off Finance/Plans --now` puts what you saved into `spoondrive-unsent` in
  your home folder, and `spoondrive on` with the new address turns the folder on again. To save there, open it with
  `spoondrive write on`.
- **"you have it open somewhere else"**: the same, and it is you, in a browser or on another computer. Close it there.
  SharePoint can take some minutes to notice that.
- **"there is no room left for it on SharePoint"**: the site has reached its limit. Delete something there, and run
  `spoondrive send`.
- **Excel cannot save a new workbook, and Word can**: Excel makes no file in a folder with `[` or `]` in its name, or below
  one. It is the same on an ordinary disk. In Explorer, right-click and choose **New**, or save the workbook elsewhere
  and copy it here. Excel changes and saves a workbook that is there already.
- **A second file with "(conflict …)" in its name**: somebody else saved the file after you had opened it. Their version has
  the old name, and yours has the new one. Compare the two, and delete one in the browser.
- **A window of Explorer or a shell is suddenly in a folder with another name**: somebody else has renamed or moved the
  folder that it was in, and [it went along](commands.md#working-in-one-folder-with-others).
- **A folder is there again that somebody else has deleted**: one of your programs worked in it, and has saved a file there
  after that.
- **A second file with "(recovered …)" in its name**: the computer or the program stopped while the file was being
  written. This is as far as it got.
- **"1 file is not on SharePoint yet"**: `off`, `logout`, `reset` and `write off` stop at this, so that nothing is lost.
  With `--now` they go on, and [the file stays on this computer](commands.md#files-that-are-not-on-sharepoint-yet).
- **"No space left on device"**: a file is kept on this disk until SharePoint has it, and there is no room for it. Limit
  the copies with [`spoondrive cache size`](commands.md#spoondrive-cache), or make room.

## Stopping the drive

- **"programs still use the folder"**: the message names the programs. Often it is your own terminal, after a `cd` into
  the folder. Leave the folder and try again, or stop the drive anyway with `spoondrive down --now`.
- **"the drive does not answer"**: `spoondrive up` restarts a drive that hangs.
- **`ls ~/SharePoint` says "Transport endpoint is not connected"**: the drive was killed. `spoondrive up` cleans up and
  starts it again.

## It is slow

`spoondrive status` shows the speed of each library and which programs read. [Internals](internals.md#speed) has
measurements to compare with.

- **Only the first time**: that is the download. Files that you read before come from this disk.
- **Every time**: the copies may be too small for what you work with. `spoondrive cache` shows how much they use, and
  `spoondrive cache size 20G` raises the limit.
- **A program goes through thousands of small files**: after 1,200 requests in a row, spoondrive sends 4 each second, to
  stay below what Microsoft takes from one person. Folders go first, so that you can still look around meanwhile.
  `spoondrive status --json` has the number of `requests` that the drive has sent in the last 5 minutes. What it sent
  before a restart is not in that number, and counts for the limit all the same.
  [`find`](commands.md#spoondrive-find), [`search`](commands.md#spoondrive-search) and
  [`read`](commands.md#spoondrive-read) answer most questions about many files with a few requests.
- **The state is `waiting`**: SharePoint asked for a pause, because it is busy or got too many requests. The drive waits
  as long as SharePoint asks, and continues by itself.
- **An indexer or a backup reads everything**: BY in `spoondrive status` names it. Exclude `~/SharePoint` or `S:\` in its
  settings. The search of Windows leaves the drive out by itself, because it is one in the network.
- **Explorer is slow in a folder with many pictures**: with large icons it reads every file for its preview. The view
  Details reads none.
- **`ls -R`, `find` or `du` over a large library**: the first time, each folder is one request until the index of names is
  there, and a library with thousands of folders takes minutes. After that it is a few requests for everything. A program
  that needs one folder is faster with only that one, and you can turn on
  [only that folder](commands.md#names-and-addresses).

## Containers and Kubernetes

- **"this container may not mount"**: the container was started without the rights to mount. The message names them, and
  [Docker](containers.md#docker) has the whole command.
- **"is not a shared mount"**, from Docker: the system does not share mounts, which is usual on WSL and without systemd.
  [One line](containers.md#on-wsl-and-without-systemd) fixes it for good.
- **The folder on the host is empty**: the container needs `:rshared` after the path of its volume. On Docker Desktop
  the folder stays empty, because containers there run in a virtual machine.
- **Another container does not see the libraries after a restart of the drive**: mount the parent folder with `rslave`,
  as in [Other containers](containers.md#other-containers).
- **The container is unhealthy, or the pod is not ready**: `docker exec spoondrive spoondrive status --ready` prints the
  reason. Most often [the sign-in expired](containers.md#when-the-sign-in-expires).

## Opening an issue

The [bug report](https://github.com/kanggu12/spoondrive/issues/new?template=bug_report.yml) asks for these:

- the command or program, what you expected, and what happened
- the output of `spoondrive doctor`
- the lines of `spoondrive log` from around that time
- the versions of spoondrive, your system and your browser

The first two contain your address and the name of your company's server. Replace them, and leave out the names of sites
and files. Never post cookies or the code of a sign-in.
