#!/bin/sh -e
# shellcheck shell=dash
#
# Prints the release notes of a version tag: the subjects of the commits since
# the version tag before it, grouped by their conventional prefix.
#
# usage: release-notes.sh <tag>

_fail() {
    printf 'release-notes: %s\n' "$1" >&2
    exit 1
}

# The nearest version tag among the ancestors of the commit before tag $1, or
# nothing when there is none. A pkg/v* tag never matches: it does not start
# with v.
_previous_tag() {
    git describe --tags --abbrev=0 --match 'v[0-9]*.[0-9]*.[0-9]*' "$1^" 2>/dev/null || true
}

# Groups "<hash> <subject>" lines by the type of the subject. The release
# commit itself is left out, and a subject with no known type goes last.
_group() {
    awk '
        BEGIN {
            n = split("feat fix perf refactor docs test bench ci chore revert other", order, " ")
            title["feat"] = "features"
            title["fix"] = "fixes"
            title["perf"] = "performance"
            title["refactor"] = "refactors"
            title["docs"] = "docs"
            title["test"] = "tests"
            title["bench"] = "benchmarks"
            title["ci"] = "ci"
            title["chore"] = "chores"
            title["revert"] = "reverts"
            title["other"] = "other"
        }
        {
            hash = $1
            subject = substr($0, length(hash) + 2)
            type = "other"
            text = subject
            if (match(subject, /^[a-z]+(\([^)]*\))?[!?]?: /)) {
                head = substr(subject, 1, RLENGTH - 2)
                rest = substr(subject, RLENGTH + 1)
                sub(/[!?]$/, "", head)
                scope = ""
                open = index(head, "(")
                if (open > 0) {
                    scope = substr(head, open + 1, length(head) - open - 1)
                    head = substr(head, 1, open - 1)
                }
                if (head == "release") {
                    next
                }
                if (head in title && head != "other") {
                    type = head
                    text = (scope != "" ? "**" scope "**: " : "") rest
                }
            }
            items[type] = items[type] "- " text " (" hash ")\n"
        }
        END {
            for (i = 1; i <= n; i++) {
                if (order[i] in items) {
                    printf "## %s\n\n%s\n", title[order[i]], items[order[i]]
                }
            }
        }
    '
}

main() {
    [ $# -eq 1 ] || _fail "usage: release-notes.sh <tag>"
    local tag="$1"
    git rev-parse --verify --quiet "refs/tags/${tag}^{commit}" >/dev/null || _fail "no tag ${tag}"

    local previous range
    previous=$(_previous_tag "${tag}")
    range="${tag}"
    if [ -n "${previous}" ]; then
        range="${previous}..${tag}"
    fi

    local commits
    commits=$(git log --no-merges --reverse --format='%h %s' "${range}")
    local notes
    notes=$(printf '%s\n' "${commits}" | _group)
    if [ -z "${notes}" ]; then
        notes="no changes."
    fi
    printf '%s\n' "${notes}"

    if [ -n "${previous}" ] && [ -n "${GITHUB_REPOSITORY}" ]; then
        printf '\n**full changelog**: https://github.com/%s/compare/%s...%s\n' \
            "${GITHUB_REPOSITORY}" "${previous}" "${tag}"
    fi
}

main "$@"
