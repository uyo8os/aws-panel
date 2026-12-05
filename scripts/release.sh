#!/usr/bin/env bash
set -euo pipefail

fail() { printf '%s\n' "$*" >&2; exit 1; }

case ${GITHUB_EVENT_NAME:-} in
    push) tag=$GITHUB_REF_NAME ;;
    workflow_dispatch)
        [[ $GITHUB_REF_TYPE == branch ]] || fail 'Select a branch when running Publish release.'
        tag=${REQUESTED_TAG:-}
        ;;
    *) fail 'Release requires a version tag push or a manual run.' ;;
esac
[[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || fail 'Version must match vX.Y.Z.'
version=$(<internal/app/buildinfo/VERSION)
[[ $tag == "v$version" ]] || fail "$tag does not match project version $version."
commit=$(git rev-parse HEAD)

check_remote() {
    local refs releases
    refs=$(git ls-remote --tags origin "refs/tags/$tag" "refs/tags/$tag^{}")
    tagged_commit=$(awk -v ref="refs/tags/$tag" '
        $2 == ref { tag = $1 }
        $2 == ref "^{}" { peeled = $1 }
        END { print (peeled != "" ? peeled : tag) }
    ' <<< "$refs")
    if [[ -n $tagged_commit && $tagged_commit != "$commit" ]]; then
        fail "Tag $tag points to $tagged_commit, expected $commit."
    fi
    if [[ $GITHUB_EVENT_NAME == push && -z $tagged_commit ]]; then
        fail "Pushed tag $tag no longer exists."
    fi
    releases=$(gh api --paginate "repos/$GITHUB_REPOSITORY/releases?per_page=100" \
        --jq ".[] | select(.tag_name == \"$tag\") | .id")
    [[ -z $releases ]] || fail "A release or draft for $tag already exists."
}

check_remote
case ${1:-} in
    verify)
        printf 'tag=%s\ncommit=%s\n' "$tag" "$commit" >> "$GITHUB_OUTPUT"
        ;;
    publish)
        dist=${2:?Artifact directory required}
        install -m 0755 scripts/deploy.sh "$dist/aws-panel-deploy.sh"
        (
            cd "$dist"
            sha256sum aws-panel_linux_amd64.tar.gz aws-panel_linux_arm64.tar.gz aws-panel-deploy.sh > SHA256SUMS
        )
        if [[ -z $tagged_commit ]]; then
            git push origin "$commit:refs/tags/$tag"
        fi
        check_remote
        [[ $tagged_commit == "$commit" ]] || fail "Tag $tag is unavailable for publication."
        gh release create "$tag" --repo "$GITHUB_REPOSITORY" --verify-tag --latest --generate-notes --title "$tag" \
            "$dist/aws-panel_linux_amd64.tar.gz" "$dist/aws-panel_linux_arm64.tar.gz" \
            "$dist/aws-panel-deploy.sh" "$dist/SHA256SUMS"
        ;;
    *) fail 'Expected verify or publish.' ;;
esac
