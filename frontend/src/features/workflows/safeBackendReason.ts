const safeReasons = new Set([
  'The run has too much to show in one confirmation. Shorten arguments or split the workflow.',
  'Loop limit reached. Continue with the last result or cancel the run.',
  'The stored loop rounds do not match. Start a fresh run.',
  'The loop is not waiting at its limit. Refresh the run.',
  'Give each loop a unique valid ID.',
  'Choose existing loop endpoints in workflow order.',
  'Set loop rounds from 2 to 10.',
  'Enable the first and last loop steps.',
  'Choose nonoverlapping loops.',
  'Move approvals outside the loop.',
  'Set a positive timeout for every loop step.',
  'Choose a required final-line verdict and a listed value on the unconditional last step.',
  'Choose exactly one loop stop comparison.',
  'List at least two final-line values for the loop verdict.',
  'Choose an approval target outside the loop.',
  'List each final-line value only once.',
  'Reduce loops to at most 100 expanded steps.',
  'Rename the step whose ID a loop generates, such as one ending in -r2 or -limit.',
  'Use final-line output only on an agent or command.',
  'Add allowed values to the final-line output.',
  'Use nonblank single-line values without surrounding whitespace.',
  'Use values only with final-line output.',
  'Use a declared required output for references within a loop.',
  'Use previous output content from the same loop.',
  'Use a sequence for loops.',
  'Use a mapping for each loop.',
  'Use a mapping for the loop verdict.',
  'Use a sequence for final-line values.',
  'Use a string for this field.',
  'This project was removed from Vela, so nothing can start in it.',
  'Shorten the description to 500 characters or fewer.',
  'Enter a model ID or alias without spaces or leading flags.',
  'Unsupported effort for this agent. Edit the profile or use the CLI default.',
  'Workspace files or Git state changed since the checkpoint. Review the changes or start a fresh run.',
  'Workspace is busy with another active run.',
  'Workspace state could not be verified. Check the folder and Git repository.',
  'Previous attempt outcome is uncertain. Inspect workspace state before continuing.',
  'Workflow review is required before continuing.',
  'Approval review is required before continuing.',
  'Confirmation was cancelled.',
  'Maximum concurrent runs reached. Wait for an active run to finish.',
  'Execution state changed; refresh before repeating this action.',
  'Enter a workflow name.',
  'Add at least one workflow step.',
  'Reduce the step timeout.',
  'Reduce the number of attempts.',
  'Use exit codes from 0 to 255.',
  'This version is out of date. Reopen the saved workflow.',
  'Choose a YAML file up to 8 MiB.',
  'Save the YAML file as UTF-8.',
  'Executable missing or not runnable. Check its path and execute permission.',
  'Check the step references and available outputs.',
  'Choose a permission level that this agent supports.',
  'Skills can be turned on for Codex only.',
  'A Claude step with MCP servers on cannot have a prompt that starts with "/".',
  'A profile\'s level or switches changed since this run was reviewed. Restore them or use Run again.',
  'A profile this run used was removed. Use Run again.',
  'A model or effort choice must name an enabled agent step.',
  'A model or effort chosen for the earlier run no longer fits its step. Start from the run dialog.',
  'Editing without asking needs Claude Code with workspace-write or run-commands permission.',
  'Remove environment references from the agent profile. Vela cannot apply them.',
  'Profile not found. Select an existing profile or use the CLI default.',
  'More than one profile matches. Rename the conflicting profile.',
  'Choose a profile for the agent selected on this step.',
  'Use an absolute executable path or a command name on PATH.',
  'Run inputs must be UTF-8 text without NUL characters.',
  'Remove credentials from run inputs.',
  'An input is no longer defined. Reopen the workflow.',
  'Fill in every required run input.',
  'Check prompt files for missing, blank or invalid text and references.',
  'The workflow version changed. Reopen the saved workflow.',
  'Project settings, context or prompt files changed. Reopen and review the workflow.',
  'Remove environment references from the project. Vela cannot apply them.',
  'A context file changed. Review the workflow again.',
  'Supply a value for the input used in the template.',
  'This step cannot read artifact paths. Reference the output content instead.',
  'Check that each referenced context file is configured and readable.',
  'Resolved text exceeds 1 MiB. Shorten inputs or use an output path.',
  'Keep shell options and scripts static. Pass inputs as separate arguments.',
  'The resolved prompt is blank. Add text or fill in its inputs.',
  'The prompt is empty if its conditional producer is skipped, and the step would fail.',
  'Another step\'s condition reads this step\'s output, so it cannot be skipped.',
  'Steps protected by an approval cannot be retried, even when a condition skipped that approval. Start a linked rerun.',
  'Enable an agent or command step before running.',
  'Enter a single-line profile name of up to 200 bytes.',
  'Choose Claude Code, Codex or Antigravity.',
  'Enter an absolute executable path or leave it blank to search PATH.',
  'This profile no longer exists. Reopen Agents.',
  'That profile name is already in use. Choose another name.',
  'Use workflow version 1.',
  'Set version to the integer 1.',
  'Add a workflow name and at least one step.',
  'Use letters, digits, underscores or non-leading hyphens for input names.',
  'Set the input type to string.',
  'Use letters, digits, underscores or non-leading hyphens for step IDs.',
  'Give each step a unique ID.',
  'Use a nonnegative timeout and at least one attempt.',
  'Remove command and approval fields from the agent step.',
  'Use a relative prompt file path and remove the inline prompt.',
  'Add a prompt or prompt file.',
  'Remove agent and approval fields from the command step.',
  'Enter a command executable.',
  'Remove execution settings and outputs from the approval.',
  'Choose agent, command or approval as the step type.',
  'Enter an approval action.',
  'Choose a later step as the approval target.',
  'Choose an enabled agent or command as the approval target.',
  'Enable the approval or disable its target.',
  'Use a valid identifier for each output.',
  'Give each output a unique relative filename.',
  'Use final_response only on an agent.',
  'Use stdout only on a command.',
  'Set a workspace-relative path for the file output.',
  'Choose stdout, final_response, final_line or file as the output source.',
  'Remove the path from non-file outputs.',
  'Check the template reference syntax.',
  'Close the template reference with }}.',
  'Reference a declared workflow input.',
  'Reference an existing producer step.',
  'Move the producer before the step that uses its output.',
  'Enable the referenced producer step.',
  'Reference an output declared by the producer.',
  'Import one YAML document at a time.',
  'Replace the null list entry with a value.',
  'Use an integer instead of a quoted or fractional number.',
  'Remove the duplicate YAML key.',
  'Remove or correct the unknown YAML field.',
  'Use the expected YAML value type.',
  'Check YAML indentation and mapping keys.',
  'Add the missing colon after the YAML key.',
  'Check YAML indentation and quote values containing colons.',
  'Supply a YAML value and close any open lists or mappings.',
  'Enter a YAML workflow before importing.',
  'Check YAML syntax and indentation.',
  // MCP servers of a profile, and the native question that precedes a check.
  'Choose at least one MCP server, or turn MCP servers off.',
  'Choose at most 64 MCP servers.',
  'An MCP server name must be a single line of up to 200 bytes.',
  'Vela could not read the MCP servers of Codex. Verify the executable path.',
  'check cancelled',
  // A comparison that an address asks for.
  'Choose two different runs.',
  'Choose two runs of the same workflow.',
  'That step or attempt is not in this comparison.',
  // Commit identities in Settings and Projects.
  'Enter both a name and an email.',
  'Shorten the name and email to 200 bytes or fewer.',
  'Use single-line UTF-8 text without angle brackets or control characters.',
  'Enter an email address containing @.',
  'This identity no longer exists. Reopen Settings.',
  'This name and email are already in the list.',
  "Could not read Git's name and email.",
  // Worktrees.
  'Worktrees are not configured for this Vela instance.',
  "The run's worktree is gone, so this run cannot continue.",
  "Could not verify the run's worktree.",
  'Could not read the Git repository for a worktree.',
  'Could not create a Git worktree for this run.',
  'Could not compare context files with the current commit.',
  'Could not compare .mcp.json with the current commit.',
  'This project is not in a Git repository, so it cannot run in a worktree.',
  'This Git repository has no commit yet. Make a commit first, or run without a worktree.',
  'This repository is in the middle of a merge, rebase or similar Git operation. Finish it first, or run without a worktree.',
  'Bare Git repositories cannot run in a worktree.',
  'Repositories with sparse checkout enabled cannot run in a worktree.',
  "The project's working directory does not exist in the current commit. Commit it first, or run without a worktree.",
  "The project's working directory was not created in the worktree.",
  'This run does not have a Git worktree.',
  'A run that uses this worktree has not ended.',
  'This worktree is already being removed.',
  'The worktree is already gone.',
  'Vela cannot check what would be lost in this folder. Remove it in Finder instead.',
  'What would be lost has changed. Look again. Nothing was removed.',
  'The worktree could not be removed.',
  'Worktree removal confirmation is not available.',
  'Opening folders in Finder is not available.',
  'The folder does not exist.',
  // Change review, commit and push.
  'This review is out of date. Refresh it.',
  "A step's outcome is unknown and its process may still be writing. Inspect the workspace before reviewing changes.",
  'Another worktree action is already in progress for this worktree.',
  'Commit and push confirmation is not available.',
  'The commit identity changed or is no longer available. Refresh the review.',
  "The project's commit identity changed. Refresh the review.",
  'The chosen remote is not part of this review. Refresh it.',
  'There are no commits beyond the base to push.',
  'This change has files stored by Git LFS. Push this branch from a terminal so LFS uploads their content.',
  'This remote has more than one push URL.',
  "The worktree has a detached HEAD. Switch back to the run's branch first.",
  "The worktree is on another branch. Switch back to the run's branch first.",
  'The worktree has no commit yet.',
  'The worktree is in the middle of a merge, rebase or similar Git operation.',
  'The base commit is no longer part of the branch.',
  'Sparse checkout is enabled in this worktree.',
  'The worktree contains a nested repository or changed submodule.',
  'Vela could not read a file while preparing the change.',
  'Possible secret found in the change. Remove it before committing.',
  'That file is not part of this review.',
  'The worktree changed since this review was prepared. Refresh the review.',
  'There is nothing to commit.',
  'Enter a valid UTF-8 commit message without NUL characters.',
  'The commit name or email is invalid.',
  'The commit was made, but the worktree index was not updated.',
  "The remote's push address changed since this review was prepared.",
  'The remote branch has newer commits. Pull or push from a terminal.',
  'The remote requires authentication. Push from a terminal or configure credentials.',
  'Could not reach the remote repository.',
  'The push was rejected by the remote.',
  "Git output exceeded Vela's size limit.",
  'Git could not complete the request.',
  'Possible secret found in the commit message or identity. Remove it before committing.',
  'The commit was made, but Vela could not record it in history.',
  'The push was cancelled or timed out. It may have arrived on the remote; pushing again is safe.',
  // Single-step tests.
  'This is a test of one step. Test it again from the workflow page.',
  'A test of one step cannot be compared.',
  'Remove credentials from the samples.',
  'Samples must be UTF-8 text without NUL characters.',
  'Automatic resume is not available for a step test.',
  'That step is not in this workflow.',
  'Enable the step and save the workflow before testing it.',
  'Approval steps cannot be tested.',
  'Steps protected by an approval cannot be tested.',
  'Remove inputs that this step does not use.',
  'Supply every required sample.',
  'Remove samples that this step does not use.',
  'Choose a listed value for the sample.',
  'Choose a real run of this workflow.',
  // Session continuity validation.
  'Choose an existing step to continue a session.',
  'Enable the continued step, or start a new session.',
  'Choose an agent step to continue a session.',
  'Choose a step that uses the same agent to continue its session.',
  'A step can continue its own session only inside a loop.',
  'Choose an earlier step to continue a session.',
  // Agent questions.
  'Remove credentials from the answer.',
  // Antigravity.
  'MCP servers cannot be turned on for Antigravity.',
  'Choose a model for Antigravity.',
  'Choose an effort for Antigravity: low, medium, high or xhigh.',
  'Choose an Antigravity profile for this step.',
  'An Antigravity step cannot have a prompt that starts with "/".',
  'The workspace path contains characters that Antigravity cannot use in permission rules.',
  'Session continuity is not available for Antigravity yet.',
  'Vela could not prepare its private folder for Antigravity. The folder agy next to its database must be a real folder, not a link.',
])

function messageOf(err: unknown): string | null {
  let message = typeof err === 'object' && err && 'message' in err ? err.message : err
  if (typeof message !== 'string') return null
  if (message.trimStart().startsWith('{')) {
    try { message = JSON.parse(message).message } catch { return null }
  }
  return typeof message === 'string' ? message.trim() : null
}

const saveReasons = new Map([
  ['could not write exported file', 'The file could not be written. Choose another folder or file name.'],
  ['could not choose save location', 'The save dialog did not give a location.'],
])

// Follows the general message of an export. Only a location that could not be used is told apart.
export function saveReason(err: unknown) {
  return saveReasons.get(messageOf(err) ?? '')
}

export function safeBackendReason(err: unknown, steps?: readonly { ID: string }[] | 'yaml' | null): string | null {
  const text = messageOf(err)
  if (text === null) return null
  switch (text) {
    case 'invalid or sensitive configuration': return 'Remove sensitive values and check the configuration.'
    case 'record unavailable, changed or in use': return 'The saved record is unavailable. Refresh and try again.'
    case 'check the workspace and project-relative paths': return 'Check the workspace folder and configured context files.'
    case 'review this workflow and project before starting': return 'Reopen and review the project, context files and workflow before starting.'
    case 'check required inputs and workspace prompt files': return 'Check that prompt files are readable and contain valid text and references.'
    case 'execution state changed; refresh before repeating this action': return 'Execution state changed; refresh before repeating this action.'
    case 'interactive tool response is not supported or request is no longer active': return 'This question is no longer waiting for an answer.'
  }
  if (/^Used by [^\r\n]+\. Choose another identity there first\.$/.test(text)) return text
  const relPath = '(?!\\/)(?!\\\\)(?!\\s)(?!(?:[^/\\r\\n]*\\/)*\\.\\.(?:\\/|$))[^\\x00-\\x1f\\x7f]*\\S'
  if (new RegExp(`^Commit ${relPath} first, or run without a worktree\\. It differs from the commit the worktree starts from\\.$`).test(text)) return text
  if (new RegExp(`^The worktree contains a nested repository or changed submodule at ${relPath}\\.$`).test(text)) return text
  if (new RegExp(`^Vela could not read ${relPath} while preparing the change\\.$`).test(text)) return text
  if (new RegExp(`^Possible secret found in ${relPath}\\. Remove it before committing\\.$`).test(text)) return text
  if (/^The remote requires authentication\. Push from a terminal or configure credentials\. [^\x00-\x1f\x7f]{1,320}$/.test(text)) return text
  if (/^The push was rejected by the remote\. [^\x00-\x1f\x7f]{1,320}$/.test(text)) return text
  if (/^(?:Supply a sample for |Remove the unused sample )(?:steps|previous)\.[a-zA-Z0-9_][a-zA-Z0-9_-]*\.outputs\.[a-zA-Z0-9_][a-zA-Z0-9_-]*\.content\.$/.test(text)) return text
  if (/^Choose a listed value or leave (?:steps|previous)\.[a-zA-Z0-9_][a-zA-Z0-9_-]*\.outputs\.[a-zA-Z0-9_][a-zA-Z0-9_-]*\.content empty\.$/.test(text)) return text
  if (/^Vela works with Antigravity \d+\.\d+\.\d+\. This is \d+\.\d+\.\d+\.$/.test(text)) return text
  const step = /^step ([\w-]+): /.exec(text)
  const reason = text.replace(/^(?:YAML line \d{1,7}|step [\w-]+): /, '')
  if (!safeReasons.has(reason)) return null
  // A YAML draft can introduce IDs that the saved form cannot verify.
  if (step && steps === 'yaml') return reason
  if (step && steps !== 'yaml' && !steps?.some(s => s.ID === step[1])) return null
  return text
}
