# The spoondrive chart

[spoondrive](https://github.com/kanggu12/spoondrive) shows the document libraries of SharePoint Online as folders. This
chart runs it on every node of a cluster, and pods read the libraries through a volume claim. It needs Kubernetes 1.25
or newer, and Helm 3.14 or newer or Helm 4.

```sh
kubectl create namespace spoondrive
spoondrive login --print | kubectl create secret generic sharepoint --namespace spoondrive --from-file=cookie=/dev/stdin
helm install spoondrive oci://ghcr.io/kanggu12/charts/spoondrive --version X.Y.Z --namespace spoondrive \
  --set server=contoso.sharepoint.com,cookie.existingSecret=sharepoint \
  --set 'libraries={finance/documents}' --set 'claims={apps}'
```

The second line opens a browser window to sign in.
[Containers and Kubernetes](https://github.com/kanggu12/spoondrive/blob/main/docs/containers.md#kubernetes) explains how
to do it without spoondrive on your computer, how a pod uses the claim, and what to do when the sign-in expires.

## Values

| Value | Default | What it sets |
|:---|:---|:---|
| `server` | | The address of SharePoint, such as `contoso.sharepoint.com`. Required. |
| `cookie.existingSecret` | | The name of a Secret with the sign-in. Either this or `cookie.value` is required. |
| `cookie.key` | `cookie` | The key in that Secret. |
| `cookie.value` | | The sign-in itself. The chart then creates the Secret. |
| `libraries` | `[]` | The libraries to show, by name, by a part of the name that only one library has, or by address. |
| `write` | | A folder of these libraries in which pods may save, by its whole path or its address. If empty, everything is for reading only. Pods cannot delete, move or rename what is on SharePoint, and no value changes that: whatever cleans up a node or a pod would delete the files on SharePoint too. |
| `offline` | | A folder of these libraries that every node keeps as a whole, by its whole path or its address, so that pods can read it while SharePoint does not answer. It takes its room in `state`, on top of `cache`. |
| `owner` | | Who may save in `write`: the user that the pods run as, such as `1000` or `1000:100`. If empty, only root. |
| `claims` | `[]` | The namespaces that get a volume claim, with the name of the release. They have to exist. |
| `folder` | `/var/lib/spoondrive/mnt` | The folder on every node in which the folder `SharePoint` appears. |
| `state` | `/var/lib/spoondrive/state` | The folder on every node for the renewed sign-in, the copies, and what pods saved until SharePoint has it. |
| `cache` | `5G` | How much disk space the copies may use on a node. |
| `image.repository` | `ghcr.io/kanggu12/spoondrive` | The image. |
| `image.tag` | | The release. If empty, the one that belongs to the chart. |
| `image.digest` | | `sha256:...` of the image. It takes precedence over the tag. |
| `image.pullPolicy` | `IfNotPresent` | When the image is pulled. |
| `imagePullSecrets` | `[]` | The Secrets for a registry that requires a sign-in. |
| `nameOverride` | | Replaces `spoondrive` in the names and labels. |
| `fullnameOverride` | | Replaces the whole name of everything that the chart creates. |
| `resources` | 20m CPU, 64 to 512 MiB | The requests and limits of the pod. Up to 64 MiB hold what was read last, and up to 64 MiB what is being fetched. |
| `nodeSelector` | `kubernetes.io/os: linux` | The nodes to run on. |
| `tolerations`, `affinity` | | The same. A node with a taint needs a toleration. |
| `priorityClassName` | | The priority of the pods. |
| `updateStrategy` | one node at a time | How the nodes are updated. |
| `podAnnotations`, `podLabels` | `{}` | Additional annotations and labels of the pods. |
| `extraEnv` | `[]` | Additional variables, such as `HTTPS_PROXY`. |
| `serviceAccount.create` | `true` | Create a service account for the pods. They get no token for the API of Kubernetes. |
| `serviceAccount.name`, `serviceAccount.annotations` | | Its name and annotations. |

- **A second release** in the same cluster needs its own `folder` and `state`.
- **To change `folder` when `claims` are in use**, uninstall the chart and install it again, because Kubernetes does not
  change the path of an existing volume.

## Uninstall

```sh
helm uninstall spoondrive --namespace spoondrive
```

This removes the libraries from the nodes, and each claim once no pod uses it. The Secret that you created stays, and so
does `/var/lib/spoondrive` on every node, with the renewed sign-in and the copies. Delete both if you no longer need them.
With `write`, look for files that are not on SharePoint first. `state/spoondrive/outbox` in that folder has what still
waited, and `state/spoondrive/unsent` what waited in a folder that was closed. A `folders.numbers` alone in the first is no
file of anybody: it has the numbers of the folders that are open.
