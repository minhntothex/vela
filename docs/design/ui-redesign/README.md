# Vela desktop design studies

**Recommend [Harbor](harbor.html).** While approval waits at step 5, the developer can read the exact report from step 4, see the test evidence and check the protected command without changing views. The editor puts the same steps in the same place. This keeps the current navigation and gives long workflows room to grow. The main tradeoff is a narrower log.

Open any HTML file locally. Each contains two 1200 × 800 windows stacked vertically. The footer links jump between the live monitor and Workflows editor. The theme button changes both windows. All other controls are illustrations. The files use system fonts, inline icons and the repository’s [Mochi artwork](../../../build/appicon.svg).

All three show the same fictional Atlas run, adapted from the [six-step workflow](../../examples/feature.yaml). Review is selected, Approve is waiting, and Summary is blocked. In the editor, trace the two prompt references to the required report that Approve will use.

| Study | Live monitor | Workflows editor | Best fit and cost |
| --- | --- | --- | --- |
| [Harbor](harbor.html) | A permanent navigation rail, vertical steps, report and log in the middle, approval on the right. | Step list, form and output inspector line up with the monitor. | Moving between authoring and review. Long log lines wrap sooner. |
| [Relay](relay.html) | A horizontal sequence frees up a wide terminal. The report is condensed below the log. | The sequence sits above a wide prompt and a separate output column. | Debugging commands and checking event order. More than six steps would need horizontal scrolling and keyboard reveal. |
| [Folio](folio.html) | The question comes first on the left. A typeset report occupies the center, with progress in the right margin. | The output contract leads, followed by the prompt and a numbered index. | Reading long reviews and tracing handoffs. The right-hand index is less familiar, and fewer log lines are visible. |

## Theme tokens

Use the light column on `:root` and the dark column on `.dark`. The tables cover the shadcn/ui roles used here. In every theme, `--card-foreground` follows `--foreground` and `--ring` follows `--primary`. Rejection uses `--destructive` as text on a card. The final three color rows are Vela extensions.

### Harbor

Cool blue surfaces, rounded panels and a system sans. Teal marks the action that continues the workflow.

| Variable | Light | Dark |
| --- | --- | --- |
| `--background` | `#f1f6f8` | `#0c1921` |
| `--foreground` | `#142d39` | `#eaf6fa` |
| `--card` | `#ffffff` | `#122630` |
| `--muted` | `#e9f1f4` | `#19333f` |
| `--muted-foreground` | `#435c69` | `#b2cbd6` |
| `--primary` | `#006079` | `#75dcf3` |
| `--primary-foreground` | `#ffffff` | `#092631` |
| `--accent` | `#d5eff6` | `#164456` |
| `--accent-foreground` | `#00475c` | `#c1f2ff` |
| `--border` | `#c6d7df` | `#334e5a` |
| `--input` | `#718b98` | `#7296a5` |
| `--destructive` | `#a12c32` | `#ffabae` |
| `--success` | `#086449` | `#70e4ba` |
| `--warning` | `#794000` | `#ffda89` |
| `--warning-background` | `#fff0ce` | `#493413` |
| `--radius` | 12px | 12px |

### Relay

A square grid and monospaced text keep timestamps aligned. Opens in dark mode.

| Variable | Light | Dark |
| --- | --- | --- |
| `--background` | `#f3f5f3` | `#0d1110` |
| `--foreground` | `#171f1c` | `#e5eee8` |
| `--card` | `#ffffff` | `#121916` |
| `--muted` | `#e9eeeb` | `#1a2420` |
| `--muted-foreground` | `#45564d` | `#afc3b6` |
| `--primary` | `#145930` | `#9ff492` |
| `--primary-foreground` | `#ffffff` | `#0b2013` |
| `--accent` | `#d5f5df` | `#203d2a` |
| `--accent-foreground` | `#103f26` | `#cdffcb` |
| `--border` | `#bfcac2` | `#35463c` |
| `--input` | `#708478` | `#738f80` |
| `--destructive` | `#a22630` | `#ff9b9b` |
| `--success` | `#105d35` | `#99efac` |
| `--warning` | `#734100` | `#ffda85` |
| `--warning-background` | `#fff0bf` | `#422f0e` |
| `--radius` | 3px | 3px |

### Folio

Warm paper, restrained rust accents and Georgia headings distinguish the report from the controls.

| Variable | Light | Dark |
| --- | --- | --- |
| `--background` | `#f9f5ec` | `#201a18` |
| `--foreground` | `#30211b` | `#f8f0e4` |
| `--card` | `#fffdf7` | `#29211d` |
| `--muted` | `#f2ebdf` | `#362b26` |
| `--muted-foreground` | `#655348` | `#cfbfb3` |
| `--primary` | `#82371f` | `#ffb48c` |
| `--primary-foreground` | `#ffffff` | `#351a0d` |
| `--accent` | `#f9dfcb` | `#503323` |
| `--accent-foreground` | `#642b15` | `#ffd9bf` |
| `--border` | `#d6c6b5` | `#5c473c` |
| `--input` | `#937663` | `#a38b79` |
| `--destructive` | `#962236` | `#ffabb6` |
| `--success` | `#245b45` | `#97e6b6` |
| `--warning` | `#733b0d` | `#ffdb97` |
| `--warning-background` | `#f9e7bf` | `#483514` |
| `--radius` | 6px | 6px |

## Checks and limits

I calculated sRGB relative luminance for each palette, then divided the lighter luminance plus 0.05 by the darker plus 0.05. I checked foreground, muted foreground, primary, destructive and success against background, card, muted and accent, plus the primary, accent and warning text on their paired fills. This includes some combinations unused in the mockups. Minimum ratios below are rounded down.

| Text contrast | Light | Dark |
| --- | ---: | ---: |
| Harbor | 5.88:1 | 5.85:1 |
| Relay | 6.26:1 | 5.90:1 |
| Folio | 5.70:1 | 6.39:1 |

The threshold is 4.5:1 for all text. I checked the markup and CSS for native buttons and links with a 3px focus outline and 3px offset. Completed steps have checkmarks and durations, the waiting step has a clock and label, and the final step says “Blocked”. A separate selection mark or fill identifies the report being inspected.

These are source and palette checks. Browser rendering, keyboard traversal and native WebView performance remain unverified. Before implementation, compare the studies at 100% zoom, tab through both themes, and check that the evidence, target and rejection consequence fit together. During migration, preserve step identity through reordering and keep the selected attempt stable as logs arrive. Repeat the [performance checks](../../perf.md) once the shell and monitor run with real components.
