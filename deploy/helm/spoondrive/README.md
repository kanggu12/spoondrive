# The spoondrive chart

[spoondrive](https://github.com/kanggu12/spoondrive) shows the document libraries of SharePoint Online as folders. This chart runs
it on every node of a cluster, and pods read the libraries through a volume claim. It is for Kubernetes 1.25 or newer, with Helm
3.14 or newer or Helm 4.

```sh
kubectl create namespace spoondrive
spoondrive login --print | kubectl create secret generic sharepoint --namespace spoondrive --from-file=cookie=/dev/stdin
helm install spoondrive oci://ghcr.io/kanggu12/charts/spoondrive --version X.Y.Z --namespace spoondrive \
  --set server=contoso.sharepoint.com,cookie.existingSecret=sharepoint \
  --set 'libraries={finance/documents}' --set 'claims={apps}'
```

The second line opens a browser window for the sign-in.
[Containers and Kubernetes](https://github.com/kanggu12/spoondrive/blob/main/docs/containers.md#kubernetes) says how to do without
spoondrive on your own computer, how a pod uses the claim, and what to do when the sign-in runs out.

## Values

| Value | Default | What it sets |
|:---|:---|:---|
| `server` | | The address of SharePoint, such as `contoso.sharepoint.com`. Needed. |
| `cookie.existingSecret` | | A Secret with the sign-in. This or `cookie.value` is needed. |
| `cookie.key` | `cookie` | The key in that Secret. |
| `cookie.value` | | The sign-in itself, for which the chart makes a Secret. |
| `libraries` | `[]` | What is on, and nothing else: names, parts of names that only one library has, or addresses. |
| `claims` | `[]` | Namespaces that get a volume claim with the libraries, named as the release is. They have to be there. |
| `folder` | `/var/lib/spoondrive/mnt` | The folder on every node in which the folder `SharePoint` appears. |
| `state` | `/var/lib/spoondrive/state` | The folder on every node for the renewed sign-in and the copies. |
| `cache` | `5G` | How much of a node's disk the copies may take. |
| `image.repository` | `ghcr.io/kanggu12/spoondrive` | The image. |
| `image.tag` | | The release; empty is the one the chart came with. |
| `image.digest` | | `sha256:...` of the image, which wins over the tag. |
| `image.pullPolicy` | `IfNotPresent` | When the image is pulled. |
| `imagePullSecrets` | `[]` | For a registry that asks for a sign-in. |
| `nameOverride` | | In place of `spoondrive` in the names and labels. |
| `fullnameOverride` | | The whole name of everything the chart makes. |
| `resources` | 20m CPU, 64 to 512 MiB | What the pod asks for and may use. What was read last takes 64 MiB of it, and as much again what is fetched ahead. |
| `nodeSelector` | `kubernetes.io/os: linux` | On which nodes it runs. |
| `tolerations`, `affinity` | | The same. A node with a taint needs a toleration. |
| `priorityClassName` | | The priority of the pods. |
| `updateStrategy` | one node at a time | How the nodes get a new version. |
| `podAnnotations`, `podLabels` | `{}` | More of these on the pods. |
| `extraEnv` | `[]` | More variables, such as `HTTPS_PROXY`. |
| `serviceAccount.create` | `true` | Make an account for the pods. They get no token for Kubernetes. |
| `serviceAccount.name`, `serviceAccount.annotations` | | Its name and annotations. |

A second release in the same cluster needs a `folder` and a `state` of its own. Kubernetes keeps the path of a volume as it was made, so
a change of `folder` together with `claims` is a `helm uninstall` and an install.

## Removal

```sh
helm uninstall spoondrive --namespace spoondrive
```

The libraries leave the nodes and the claims are deleted, each once no pod uses it any more. The Secret that you made stays, and so
does `/var/lib/spoondrive` on every node, which has the renewed sign-in and the copies in it: delete both.
