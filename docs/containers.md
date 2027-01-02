# Containers and Kubernetes

- [Docker](#docker)
- [Compose](#compose)
- [Signing in without typing](#signing-in-without-typing)
- [Saving files](#saving-files)
- [Other containers](#other-containers)
- [Health and logs](#health-and-logs)
- [Kubernetes](#kubernetes)

One container runs the drive for a whole machine. The libraries appear in a folder of the host, where every user and
every other container can read them, and save in the folders that you [open for that](#saving-files). In Kubernetes, one pod on each node does the same, and other pods get the libraries
as a volume.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/containers-dark.svg">
    <img alt="Two ways to run one drive for a whole machine. With Docker or Compose, the container spoondrive signs in to SharePoint Online and mounts the libraries into a folder of the host, /srv/spoondrive/SharePoint. Users of the host and other containers read it there. In Kubernetes, a pod of the DaemonSet spoondrive on every node signs in with a Secret and mounts them into a folder of the node, and pods in other namespaces read them through a volume claim." src="assets/containers-light.svg">
  </picture>
</p>

The image is `ghcr.io/kanggu12/spoondrive`, for x64 and arm64. It contains only the program and no shell.

## Docker

```sh
docker run -d --name spoondrive --restart unless-stopped \
  --device /dev/fuse --cap-drop ALL --cap-add SYS_ADMIN --cap-add DAC_OVERRIDE --security-opt apparmor=unconfined \
  -v spoondrive:/data -v /srv/spoondrive:/mnt:rshared \
  -e SPOONDRIVE_ON_HOST=/srv/spoondrive/SharePoint \
  ghcr.io/kanggu12/spoondrive

docker exec -it spoondrive spoondrive

ls /srv/spoondrive/SharePoint/Finance/Documents
```

[`spoondrive`](commands.md#spoondrive) without a command sets it up. It prints a line to run on a computer with a
browser, waits for the code that you [get there](install.md#a-server-without-a-screen), and lets you choose libraries.
If that computer has spoondrive, one line signs in, also for a container on another server:

```sh
spoondrive login --print | docker exec -i spoondrive spoondrive login --stdin
spoondrive login --print | ssh server docker exec -i spoondrive spoondrive login --stdin
```

All other [commands](commands.md) work the same way after `docker exec spoondrive`.

| Option | Why it is needed |
|:---|:---|
| `--device /dev/fuse`, `--cap-add SYS_ADMIN` | to mount the folder |
| `--cap-add DAC_OVERRIDE` | to use a folder of the host that does not belong to root |
| `--security-opt apparmor=unconfined` | on Debian and Ubuntu, AppArmor otherwise forbids containers to mount |
| `-v spoondrive:/data` | keeps the settings, the sign-in, the copies, and what was saved until SharePoint has it |
| `-v /srv/spoondrive:/mnt:rshared` | the folder of the host. With `rshared`, the host sees what the container mounts |
| `-e SPOONDRIVE_ON_HOST=…` | so that the commands print the paths of the host. The files are there without it as well |

To update, run `docker pull ghcr.io/kanggu12/spoondrive` and `docker rm -f spoondrive`, then the first command again.
The volume keeps the sign-in and the libraries that are on.

A window of the host does not show by itself what others change on SharePoint, because the container cannot see who looks
at the folder. It does so when it reads the folder again.

The host has to be Linux. On Docker Desktop, containers run in a virtual machine, and the libraries do not appear
outside of it.

### On WSL and without systemd

There, a container cannot show its mounts to the host unless a folder is marked for that, and Docker says that the path
"is not a shared mount". This marks it, now and after each restart:

```sh
sudo mkdir -p /srv/spoondrive
echo '/srv/spoondrive /srv/spoondrive none bind,rshared 0 0' | sudo tee -a /etc/fstab
sudo mount /srv/spoondrive
```

On WSL you rarely need the container. [Installed directly](install.md#wsl), spoondrive opens the sign-in window on
Windows and the folder in Explorer.

## Compose

[compose.yaml](../compose.yaml) contains all of the above, and is the only file you need:

```sh
curl -fsSLO https://raw.githubusercontent.com/kanggu12/spoondrive/v0.18.2/compose.yaml
docker compose up -d

docker compose exec spoondrive spoondrive
```

The last line signs in and lets you choose libraries.

| Variable, in the shell or in `.env` | What it sets |
|:---|:---|
| `SPOONDRIVE_VERSION` | the release, without a `v`. The default is `latest` |
| `SPOONDRIVE_FOLDER` | the folder of the host in which `SharePoint` appears. The default is `/srv/spoondrive` |
| `SPOONDRIVE_OWNER` | who can [save files](#saving-files), as `1000` or `1000:1000`. The default is root |

| Command | What it does |
|:---|:---|
| `docker compose pull && docker compose up -d` | update |
| `docker compose down` | stop the drive and take the libraries off the host. The sign-in stays |
| `docker compose down --volumes` | the same, and delete the sign-in, the copies, and all files that are not on SharePoint. [Look for them first](#files-that-are-not-on-sharepoint) |

## Signing in without typing

The command of the container can name the server, a file with the sign-in, and the libraries. Nothing is typed then:

```sh
docker run -d --name spoondrive --restart unless-stopped \
  --device /dev/fuse --cap-drop ALL --cap-add SYS_ADMIN --cap-add DAC_OVERRIDE --security-opt apparmor=unconfined \
  -v spoondrive:/data -v /srv/spoondrive:/mnt:rshared -v /etc/spoondrive:/etc/spoondrive:ro \
  ghcr.io/kanggu12/spoondrive \
  run --others --server contoso.sharepoint.com --sign-in /etc/spoondrive/cookie finance/documents design/assets
```

Create the file `cookie` on a computer with a browser, and copy it to `/etc/spoondrive` on the host:

```sh
spoondrive login --print > cookie
```

Without spoondrive on that computer, [one of the scripts](install.md#a-server-without-a-screen) with `--print` writes
the same file. [`spoondrive run`](commands.md#spoondrive-run) lists all options.

With Compose, use the second `command` in `compose.yaml` in place of the first, remove the `#` from the line for
`/sign-in`, enter your server and libraries, and put the file at `sign-in/cookie` next to `compose.yaml`.

When the sign-in expires, replace the file. The drive uses the new one within seconds.

## Saving files

Everything is for reading only until you [open a folder](commands.md#spoondrive-write):

```sh
docker exec spoondrive spoondrive write on Finance/Documents/Plans
```

All users of the host can read the libraries, but only one can save, because everything goes to SharePoint in the name of
the account that signed in. That is root, unless you name somebody else by number at the start: `id -u` prints yours.

```sh
docker run -d --name spoondrive … ghcr.io/kanggu12/spoondrive run --others --owner 1000
```

With Compose, put `SPOONDRIVE_OWNER=1000` into `.env`. If the command names the libraries, it also names the folder:

```sh
run --others --owner 1000 --server contoso.sharepoint.com --sign-in /etc/spoondrive/cookie \
  --write Finance/Documents/Plans finance/documents
```

Add `--delete` if programs should also [rename, move and delete](commands.md#spoondrive-write) in that folder. Whatever
cleans up on the host then deletes the files on SharePoint too, so leave its folder out there. With `--never-delete`
nobody can turn deleting on, not with `docker exec` either.

If somebody gives the folder another name on SharePoint, it stays open under that one, also after a restart with the old name
in the command. If somebody moves it into another folder, what is saved waits until the command has the new place, and goes
there then. `docker exec spoondrive spoondrive status` says which place that is.

If the command names another folder than before, the drive tries once more to send what still waits in the old one, for up
to 20 seconds. What SharePoint does not take it puts aside, as [below](#files-that-are-not-on-sharepoint).

`write on` and `write off` with `docker exec` count until the next restart. If you used one of them after the folder had got
another name or place, put that into the command too. Otherwise the drive is not ready then, and `status` says what is
missing.

What was saved waits in the volume `/data` until SharePoint has it, also while the container is replaced by a newer one.

### Files that are not on SharePoint

Before you delete the volume, look for files that are nowhere else. They can be in two places:

| Files | How to get them |
|:---|:---|
| that still wait | `docker exec spoondrive spoondrive send` sends them, and names what does not get through |
| whose folder was closed before they went out | `docker cp spoondrive:/data/spoondrive/unsent .` copies them here. "Could not find the file" means that there are none |

## A folder that is always here

`--offline` [keeps a folder](commands.md#spoondrive-offline) in the volume `/data` as a whole, so that it opens while
SharePoint does not answer, and what others change there is here before anybody reads it:

```sh
run --others --server contoso.sharepoint.com --sign-in /etc/spoondrive/cookie \
  --offline Finance/Documents/Plans finance/documents
```

It comes on top of what `--cache` allows. The container is healthy before all of it is there, and
`docker exec spoondrive spoondrive offline` shows how far it is. For more than one folder, use `offline on` with
`docker exec`. That lasts until the command names another folder after `--offline`, or libraries without `--offline`.

## Other containers

A container that starts after the drive can mount the folder like any other:
`-v /srv/spoondrive/SharePoint:/sharepoint:ro`. If it should also keep the libraries after a restart of the drive, mount
the parent folder with `rslave`:

```sh
docker run --rm -v /srv/spoondrive:/mnt:ro,rslave debian ls /mnt/SharePoint
```

In the Compose file of another service:

```yaml
services:
  report:
    image: debian
    command: [ls, /mnt/SharePoint/Finance/Documents]
    volumes:
      - /srv/spoondrive:/mnt:ro,rslave
```

## Health and logs

Docker reports the container as healthy when the drive is signed in, all of its libraries are there, and the folder that
`--write` names is open.

| Command | What it shows |
|:---|:---|
| `docker logs spoondrive` | the events |
| `docker exec spoondrive spoondrive status` | what is being read |
| `docker exec spoondrive spoondrive status --ready` | why the container is not healthy |

[Agents](mcp.md#connect-a-client) reach the drive with `docker exec -i spoondrive spoondrive mcp`. The paths in the
answers for programs are those in the container: `/mnt/SharePoint` is `/srv/spoondrive/SharePoint` on the host. What the
commands print without `--json` has the paths of the host, because of `SPOONDRIVE_ON_HOST`.

## Kubernetes

The Helm chart runs the drive on every Linux node, except those with a taint. It needs Kubernetes 1.25 or newer, and
Helm 3.14 or newer or Helm 4. Pods read the libraries through a volume claim.

1. Sign in, and put the sign-in into a Secret:

   ```sh
   kubectl create namespace spoondrive
   spoondrive login --print | kubectl create secret generic sharepoint --namespace spoondrive --from-file=cookie=/dev/stdin
   ```

   Without spoondrive on your computer, let [one of the scripts](install.md#a-server-without-a-screen) write the file
   `cookie`, and end the second line with `--from-file=cookie`.

2. Write `values.yaml` with your server, the libraries, and the namespaces that may read them. The namespaces have to
   exist:

   ```yaml
   server: contoso.sharepoint.com
   cookie:
     existingSecret: sharepoint
   libraries:
     - finance/documents
     - design/assets
   claims: [apps]
   ```

3. Install the chart, and wait until every node has the libraries:

   ```sh
   helm install spoondrive oci://ghcr.io/kanggu12/charts/spoondrive --version 0.18.2 --namespace spoondrive -f values.yaml
   kubectl rollout status --namespace spoondrive daemonset/spoondrive
   ```

4. Use the claim in a pod in `apps`:

   ```yaml
   spec:
     containers:
       - name: report
         image: debian
         command: [ls, /mnt/SharePoint/Finance/Documents]
         volumeMounts:
           - name: sharepoint
             mountPath: /mnt
             readOnly: true
             mountPropagation: HostToContainer
     volumes:
       - name: sharepoint
         persistentVolumeClaim:
           claimName: spoondrive
           readOnly: true
   ```

Keep both `readOnly` and `mountPropagation`:

- With `HostToContainer`, a running pod gets the libraries back after the drive was updated or restarted. Files that
  were open at that moment have to be opened again.
- Without `readOnly`, a pod that runs as root could write into the empty folder on the node while the drive is down, and
  the drive would not start again until that file is removed.

[The README of the chart](../deploy/helm/spoondrive/README.md) lists every value.

### Pods that save files

Name one folder, and the user that the pods run as:

```yaml
write: finance/documents/plans
owner: 1000
```

In the pod, leave out both `readOnly`, keep `mountPropagation`, and set `securityContext.runAsUser` to the same number.
Use another user than root: while the drive is down, only root could write into the empty folder on the node.

Pods can save and change files, and not rename, move or delete what is on SharePoint. The folder is on the node, and
whatever cleans up a node or a pod would delete the files on SharePoint too. The chart starts the drive with
`--never-delete`, so nobody can turn deleting on with `kubectl exec` either.

What a pod saved waits in the folder `state` on its node until SharePoint has it. Every node has a drive of its own, so a
file that was saved on one node shows up on the others within 30 seconds. If two nodes save the same file at the same
time, [both versions stay](commands.md#spoondrive-write).

### When the sign-in expires

The pods of the drive are then no longer ready, and their log says why. Put a new sign-in into the Secret. All nodes use
it within two minutes, without a restart:

```sh
spoondrive login --print | kubectl create secret generic sharepoint --namespace spoondrive --from-file=cookie=/dev/stdin \
  --dry-run=client -o yaml | kubectl apply -f -
```

### Update

```sh
helm upgrade spoondrive oci://ghcr.io/kanggu12/charts/spoondrive --version X.Y.Z --namespace spoondrive -f values.yaml
```

The nodes are updated one after the other. On each of them, reading fails for a few seconds until the new pod has
mounted the libraries.

### Permissions

The pods of the drive are privileged, because Kubernetes lets only a privileged container show its mounts to the node.
If your cluster enforces another level, their namespace needs the label `pod-security.kubernetes.io/enforce=privileged`.
The pods that read need no special rights: the claim also works under the level `restricted`.

Every pod with the claim reads with the account of the sign-in. It can open everything in these libraries that this
account can open.
