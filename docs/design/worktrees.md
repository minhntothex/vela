# Worktrees and approved commits

[Worktrees backlog item](../../backlogs/git-and-pr-integrations.md#worktrees-and-approved-commits) · [Commit identity backlog item](../../backlogs/commit-identity.md) · [Steps](../steps.md#worktrees-and-approved-commits)

For v3.0.0. A run can work in its own Git worktree. When it has ended, the user reviews the complete change and Vela commits, and if asked pushes, exactly what was shown.

## Decisions

1. **The commit happens on the run page, after the run.** It is not a new step type, so workflow files do not change, and there is no way to publish without the review. A workflow that commits in a command step keeps working.
2. **An approval binds to a Git tree.** Vela writes the change as a tree object, shows the difference between the base commit and that tree, and commits that same object. Nothing is staged again after the approval.
3. **The identity applies only to the commit that Vela makes.** Commits by an agent or a command step use what Git gives them. The review lists them with their author before anything is pushed.
4. **Worktrees are a choice for each run**, off by default. A project can turn it on by default.

## Checked on 2026-12-25

With Git 2.36 in a throwaway repository: a tree written through a temporary index leaves the real index alone. `commit-tree` runs no hooks and its commit holds the approved tree. `update-ref` with the expected old value refuses a branch that has moved. `git add -A` fails on a nested repository without commits, so its exit code decides. `git worktree remove` refuses changed or untracked files, but deletes ignored files without a word.

## Creating the worktree

- **Where.** `worktrees/<run id>` in Vela's data folder, on a new branch `vela/<workflow name>-<short run id>` from the project's current commit. If the project is a folder inside the repository, the workspace is the same folder inside the worktree.
- **When.** After the native confirmation and before the snapshot is saved. If the start fails, Vela removes the worktree and the branch, but only while both are as it made them.
- **Hooks** do not run for any Git command by Vela. Filters such as Git LFS do, because file content would be wrong without them.
- **Refused** when the project is not in a Git repository, has no commit, is in the middle of a merge or rebase, or uses a sparse checkout.

The preview shows the branch and base commit, and warns about what is not in the worktree: the number of uncommitted changes, ignored files such as installed dependencies or `.env`, and submodules. A context file that differs from its version in the base commit refuses the preview by name, because the agent would read other text than the reviewed one. So does `.mcp.json` when a Claude step uses servers from it. A changed prompt file is no reason: Vela sends the reviewed text from the project folder, not the one in the worktree. A working directory that the base commit does not have refuses too.

## Running in it

`Frozen.Workspace` is the worktree. The project folder still gives the review digest and the prompt files. A new `Frozen.Worktree` holds the repository, the worktree root, the branch and the base commit. Everything that compares a run's workspace with its project's folder has to use the stored worktree instead: continuing, retrying, linked reruns, approvals and automatic resume.

- The lease is on the worktree, so several runs of one project can write at the same time, up to the limit in Settings.
- A linked rerun continues in its parent's worktree, because it reuses the parent's results and fingerprint. **Run again** makes a new one.
- A missing or replaced worktree reads "The run's worktree is gone" and nothing can continue in it.

## Review, commit and push

Available on a run with a worktree once the run is completed, failed or cancelled, has no uncertain attempt and nothing works in the worktree. Vela holds the lease while it prepares and while it commits or pushes, not while the user reads. A review is out of date as soon as something changes, and the approval then refuses.

1. **Prepare.** Vela reads `HEAD` into a temporary index, adds all files that are not ignored, and writes the tree. A nested repository, an unreadable file or a value that Vela treats as a credential refuses, with the path. No change means nothing to commit.
2. **Show.** The files and the difference from the base commit to the tree, commits that steps already made, the branch, the message, and the identity with its source. Binary files show their size. A shortened difference says so and gives the number of hidden lines.
3. **Approve.** The approval covers the base, the parent commit, the tree, the message, the name and email, and for a push the remote, its URL and the branch. The native confirmation lists them.
4. **Commit.** Vela prepares again. A different tree, parent or identity refuses and shows the new state. Otherwise it creates the commit, moves the branch with the expected old value, and updates the worktree's index.
5. **Push** is a separate button, or part of the same approval. It pushes the approved commit to the branch of the same name, never with force and never to another branch. Sign-in prompts are off, so a push that needs a password fails with Git's message, redacted. The commit stays, and the push can be repeated.

Two things refuse or warn before a push. A change with files that Git LFS stores is not pushed, because the upload of their content is the `pre-push` hook's work and the remote would get pointers without content. The review says to push such a branch from a terminal. And if the base commit is not on the remote, the push also sends the user's own earlier commits: the review lists them, says how many there are and that Vela did not check them, and the approval covers their number.

**What a push can send without a commit by Vela.** If there is nothing to commit but steps have made commits, the same review pushes the tip of the branch. Vela searches those commits for credentials too. Files that are not committed do not go along, and the question says how many there are.

**A commit that was made stays made.** If the push, the record of it or the update of the worktree's index fails afterwards, the answer names the commit and says what is missing. A push that was cancelled or timed out counts as unknown: it may have arrived, and pushing again is safe.

Each publication is recorded with the run: parent, commit, tree, name, email, message, and the remote and result of a push. After a commit the workspace no longer matches the run's checkpoint, so a linked rerun is refused. The review says so.

Repository hooks such as `pre-commit` do not run, because they could change the approved content. The review says so when the repository has one. A push does not run `pre-push`.

### The review page

The review has its own page, `#/review/<run id>`, because a difference needs the width of the window. The run page leads to it with **Review changes** in the worktree panel.

- **From top to bottom:** the branch and base commit, what Vela already published for this run, commits that steps made with their authors, the changed files, and the approval. A file is closed until it is opened, and its difference is read then.
- **The approval** has the message, the identity and the destination. The message starts empty and nothing is pushed unless a remote is chosen, so the shortest way never sends anything away.
- **A refresh keeps** the message, the identity and the destination as far as they still exist. Files that were open close, because their content may be different.
- **After a commit** the page says what was made and what became of the push, then reads the change again. The next push needs that new review.
- **Leaving the page** does not stop a commit or push. Its record is on the run.
- **An interrupted run** has not ended: it can still be continued. So it offers neither the review nor the removal.

## Commit identity

- Settings keeps a list of name and email pairs. A project can choose one.
- Without a choice, Vela asks Git in the worktree, so local and conditional settings count. If Git has no name or email there, the preview says so, and the commit is refused until there is one. Git's own guess from the computer name does not count.
- The identity is passed to the one command as author and committer. Vela never edits a Git configuration.

## Removing

The run page shows the worktree's folder with **Open in Finder** and **Remove worktree**. Removal needs an ended run and an unused lease. It names what would be lost: uncommitted changes, ignored files and commits that no remote has. The branch stays unless its commits are in the base. Vela removes nothing on its own. Settings shows how many worktrees there are and their size.

- **One native question is the review.** It lists the losses, and Vela removes only if they are still the same when the user has answered. Vela holds the lease meanwhile.
- **Every run in the worktree must have ended**, not only the one on the page, because linked reruns share it. Afterwards none of them can be continued or rerun from a step. Their history, logs and results stay.
- **Commits stay with the branch**, so the question counts them as kept. Commits on a detached `HEAD` that no branch has are lost, and the question says so. So is the Git data of submodules that were checked out in the worktree.
- **A folder that Vela cannot check is never deleted**, for example when the repository was moved or the folder was replaced. The user removes it in Finder.
- **A crash during a start** can leave a worktree that no run knows. Settings counts these separately and opens the folder. Vela does not remove them, because it cannot say what they hold.

## Not included

Pull requests, merging the branch, resolving conflicts, choosing single files or lines, amending, signing, creating or switching a branch without a worktree, and notes on diff lines.
