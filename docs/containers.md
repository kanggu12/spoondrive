# Containers and Kubernetes

The image runs the drive for a whole machine: the libraries appear in a folder of the host, and everybody there and every
other container can read them. The image is `ghcr.io/kanggu12/spoondrive`, for x64 and arm64, and has the program in it and no
shell.

## Docker

```sh
docker run -d --name spoondrive --restart unless-stopped \
  --device /dev/fuse --cap-drop ALL --cap-add SYS_ADMIN --security-opt apparmor=unconfined \
  -v spoondrive:/data -v /srv/spoondrive:/mnt:rshared \
  ghcr.io/kanggu12/spoondrive

docker exec -it spoondrive spoondrive login contoso.sharepoint.com --stdin
docker exec spoondrive spoondrive on finance/documents

ls /srv/spoondrive/SharePoint/Finance/Documents
```

`login` asks for the Cookie header of a browser that is signed in: [how to copy it](install.md#a-server-without-a-screen). All
other [commands](commands.md) work the same way, after `docker exec spoondrive`.

| Part | What it is for |
|:---|:---|
| `--device /dev/fuse`, `--cap-add SYS_ADMIN` | mounting |
| `--security-opt apparmor=unconfined` | Debian and Ubuntu, where AppArmor forbids it to every container |
| `-v spoondrive:/data` | the settings, the sign-in and the copies |
| `-v /srv/spoondrive:/mnt:rshared` | the folder of the host. `rshared` lets it show what the container mounts |

The host has to be Linux. Docker Desktop runs containers in a machine of its own, and what they mount does not get out of it.

With Compose, [compose.yaml](../compose.yaml) has all of this in it. Download it and run `docker compose up -d`.

### Without typing anything

The command can bring the sign-in and the libraries with it:

```sh
docker run -d --name spoondrive --restart unless-stopped \
  --device /dev/fuse --cap-drop ALL --cap-add SYS_ADMIN --security-opt apparmor=unconfined \
  -v spoondrive:/data -v /srv/spoondrive:/mnt:rshared -v /etc/spoondrive:/etc/spoondrive:ro \
  ghcr.io/kanggu12/spoondrive \
  run --others --server contoso.sharepoint.com --cookie /etc/spoondrive/cookie finance/documents design/assets
```

`/etc/spoondrive/cookie` has the Cookie header in it. When the sign-in runs out, put a new one into the file, and the drive takes
it within seconds. [`spoondrive run`](commands.md#spoondrive-run) has all options.

### Other containers

One that starts after the drive needs nothing special: `-v /srv/spoondrive/SharePoint:/sharepoint:ro`. With the folder above it and
`rslave`, it also gets the libraries back after the drive was restarted:

```sh
docker run --rm -v /srv/spoondrive:/mnt:ro,rslave debian ls /mnt/SharePoint
```

### How it stands

Docker shows the container as healthy when it is signed in and every library can be read. `docker logs spoondrive` says what
happened, and `docker exec spoondrive spoondrive status` what is being read.

## Kubernetes

The Helm chart runs the drive on every node, for Kubernetes 1.25 or newer with Helm 3.14 or newer or Helm 4. Pods read the
libraries through a volume claim.

1. Put the Cookie header of a browser that is signed in ([how to copy it](install.md#a-server-without-a-screen)) into a file named
   `cookie`, and the file into a Secret:

```sh
kubectl create namespace spoondrive
kubectl create secret generic sharepoint --namespace spoondrive --from-file=cookie
```

2. Say what to show, and to which namespaces, in `values.yaml`:

```yaml
server: contoso.sharepoint.com
cookie:
  existingSecret: sharepoint
libraries:
  - finance/documents
  - design/assets
claims: [apps]
```

3. Install it, and wait until every node has the libraries:

```sh
helm install spoondrive oci://ghcr.io/kanggu12/charts/spoondrive --version 0.1.0 --namespace spoondrive -f values.yaml
kubectl rollout status --namespace spoondrive daemonset/spoondrive
```

4. Give a pod in `apps` the claim:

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

`HostToContainer` gives a pod that is running the libraries back when the drive was updated or restarted. A file that was open
meanwhile has to be opened again.

### A new sign-in

When the sign-in runs out, the pods of the drive are not ready any more, and their log says so. Put a new header into the
Secret. The nodes take it within two minutes, and nothing restarts:

```sh
kubectl create secret generic sharepoint --namespace spoondrive --from-file=cookie --dry-run=client -o yaml | kubectl apply -f -
```

### What it may do

Kubernetes lets only a privileged container show the node what it mounts, so the pods of the drive are privileged. Their namespace
needs the label `pod-security.kubernetes.io/enforce=privileged` where the cluster enforces another level. The pods that read need
no rights at all: the claim works under the level `restricted`.

Every pod with the claim reads with the account of the sign-in, and sees in these libraries what that account can open.

[The README of the chart](../deploy/helm/spoondrive/README.md) lists every value.
