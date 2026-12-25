# infergate-lite

## Pull requests and commits

- Open small PRs, stacked on each other where needed, for a person to review. Never merge them.
- Keep PR descriptions short and descriptive: what changed, why, and how it was checked.
- No `Co-Authored-By` trailers and no "Generated with" lines, in commits or PRs. The GitHub user is the only author.
- This repo is public. Never expose secrets, personal or sensitive information (including local paths) in commits, PRs, code, tests or logs. Check the diff before pushing.
- Commit with the GitHub noreply email already set in the repo's git config; do not change it.

## Code and tests

- Write clean code.
- Every change has unit tests.
- Every feature has a service level test in `slt/`, against real backends.
