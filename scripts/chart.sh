#!/bin/sh
# Check the Helm chart (deploy/helm/spoondrive): lint it, render it with each file of values in its ci
# folder, hold what comes out against the schemas of Kubernetes, and look that the values it must
# refuse are refused. Helm and kubeconform run in throwaway containers; no cluster is asked for
# anything.
#
#   scripts/chart.sh
#
# The oldest Helm the chart is for, and the newest of each major version. The oldest Kubernetes it
# is for, and a new one.
set -eu
cd "$(dirname "$0")/.."
helms="3.14.4 3.22.2 4.3.3"
kubernetes="1.25.0 1.34.0"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

one() {
  mkdir "$work/$1"
  git ls-files -co --exclude-standard deploy | tar -c -T - | docker run --rm -i --network none \
    --security-opt no-new-privileges --entrypoint sh "alpine/helm:$1" -c '
      set -eu
      mkdir /src /out && cd /src && tar -x
      chart=deploy/helm/spoondrive
      for values in "$chart"/ci/*.yaml; do
        helm lint --strict "$chart" --values "$values" >/tmp/lint 2>&1 || { cat /tmp/lint >&2; exit 1; }
        helm template spoondrive "$chart" --namespace storage --values "$values" >"/out/$(basename "$values")"
      done
      # refused WORDS OPTIONS...: the chart does not render with the options, and says WORDS.
      refused() {
        words=$1
        shift
        if helm template spoondrive "$chart" "$@" >/dev/null 2>/tmp/err; then echo "taken, and should not be: $*" >&2; exit 1; fi
        grep -q "$words" /tmp/err || { echo "refused in other words: $*" >&2; cat /tmp/err >&2; exit 1; }
      }
      least="--values $chart/ci/least.yaml"
      refused "server is needed"
      refused "cookie.existingSecret is needed" --set server=contoso.sharepoint.com
      # shellcheck disable=SC2086
      refused "library" $least --set library=finance
      # shellcheck disable=SC2086
      refused "libraries" $least --set "libraries[0]="
      # shellcheck disable=SC2086
      refused "folder" $least --set folder=/
      # shellcheck disable=SC2086
      refused "cache" $least --set cache=10
      # shellcheck disable=SC2086
      refused "cache" $least --set cache=0G
      # shellcheck disable=SC2086
      refused "owner" $least --set owner=minji
      # shellcheck disable=SC2086
      refused "write" $least --set write=/
      # shellcheck disable=SC2086
      refused "write needs the library" $least --set write=finance/documents/plans
      # shellcheck disable=SC2086
      refused "offline" $least --set offline=/
      # shellcheck disable=SC2086
      refused "offline needs the library" $least --set offline=finance/documents/plans
      # shellcheck disable=SC2086
      refused "delete cannot be turned on here" $least --set delete=true
      # shellcheck disable=SC2086
      helm template spoondrive "$chart" $least --set delete=false | grep -q -- "- --never-delete" || { echo "a pod could delete" >&2; exit 1; }
      # A number is one, however large, and 0 is root and not nothing.
      for owner in 0 1000650000; do
        printf "owner: %s\nwrite: finance/documents/plans\nlibraries: [finance/documents]\n" "$owner" >/tmp/owner.yaml
        # shellcheck disable=SC2086
        helm template spoondrive "$chart" $least --values /tmp/owner.yaml | grep -q -- "- \"--owner=$owner\"" || { echo "the owner $owner is lost" >&2; exit 1; }
      done
      # As a part of another chart, with a condition on it.
      # shellcheck disable=SC2086
      helm template spoondrive "$chart" $least --set enabled=true >/dev/null
      # Names that are cut stay different.
      # shellcheck disable=SC2086
      two=$(helm template customer-documents-production-europe-west "$chart" $least --set "claims={customer-reports-staging-1,customer-reports-staging-2}" | grep -c "^  volumeName: ")
      # shellcheck disable=SC2086
      names=$(helm template customer-documents-production-europe-west "$chart" $least --set "claims={customer-reports-staging-1,customer-reports-staging-2}" | grep "^  volumeName: " | sort -u | wc -l)
      if [ "$two $names" != "2 2" ]; then echo "two namespaces share a volume" >&2; exit 1; fi
      # Everything that can be a number stays a text. kubeconform looks at the outcome below.
      # shellcheck disable=SC2086
      helm template 42 "$chart" --namespace 2026 --set-string "server=contoso.sharepoint.com,cookie.existingSecret=0123,cookie.key=123,folder=/srv/my files #1" \
        --set-string "claims={123},priorityClassName=1" >/out/numbers.yaml
      helm package "$chart" --version 9.8.7 --app-version 9.8.7 --destination /tmp >/dev/null
      # shellcheck disable=SC2086
      helm template spoondrive /tmp/spoondrive-9.8.7.tgz $least | grep -q "image: \"ghcr.io/kanggu12/spoondrive:9.8.7\""
      if tar -tzf /tmp/spoondrive-9.8.7.tgz | grep -q /ci/; then echo "the checks are in the packed chart" >&2; exit 1; fi
      tar -c -C /out .
    ' | tar -x -C "$work/$1"
}
pids=
for helm in $helms; do
  one "$helm" &
  pids="$pids $!"
done
for pid in $pids; do wait "$pid"; done
# All of them make the same of it, but for the empty lines between the parts.
for helm in $helms; do diff -rB "$work/${helms%% *}" "$work/$helm"; done

mkdir "$work/schemas"
for version in $kubernetes; do
  for f in "$work/${helms%% *}"/*.yaml; do
    # Each schema is fetched once, because GitHub gives only so many in a minute. One that does not come
    # is asked for again, later each time.
    for pause in 5 20 60 0; do
      docker run --rm -i --security-opt no-new-privileges --user "$(id -u):$(id -g)" -v "$work/schemas:/schemas" \
        ghcr.io/yannh/kubeconform:v0.8.0 -cache /schemas -strict -summary -kubernetes-version "$version" <"$f" >"$work/said" 2>&1 && break
      cat "$work/said" >&2
      if [ "$pause" = 0 ] || ! grep -q "failed downloading schema" "$work/said"; then exit 1; fi
      sleep "$pause"
    done
    echo "Kubernetes $version, $(basename "$f"): $(cat "$work/said")"
  done
done
echo "chart: passed"
