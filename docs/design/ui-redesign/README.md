# Vela desktop design studies

**The app follows the [Console look](console.md)** and its [mockup](console.html). The studies below led to Harbor, the look that came before; they are kept as history.

## [Harbor 4](harbor-v4.html)

Harbor 3 extended to every screen: Overview, Projects, Workflows library and editor, Executions history and live monitor, Agents and Settings. Tokens, palette A, the Mochi ink wordmark and the collapsible sidebar are unchanged. The comparison strip is gone. The sidebar navigates, holds the light, dark and system switch and shows the version.

Management screens use one scrolling column with hairline rows, without cards or badges. Fields and copy follow the React app as of v1.0.0, with sample data. The editor mock now shows Agent and Profile on a step; Model and Effort sit on the agent profile. The Run dialog is not drawn.

Add `#settings` or `#agents-dark` to the file URL to open a screen directly. Behavior was exercised in jsdom. The live monitor was opened in Chrome on 2026-12-23 and drew as intended. The user approved this version provisionally; see the [delivery plan](plan.md) for how it is used.

## [Harbor 3](harbor-v3.html)

**Palette A (Wave) is selected.** Harbor 3 keeps the neutral surfaces, status colors and [Wave tokens](#a--wave) from Harbor 2. Use the comparison strip to choose the live monitor or Workflows editor, a wordmark and light or dark appearance. Only the Vela lettering changes with the type choice. The controls and document text use the system font.

**Recommend Mochi ink.** The rounded tips, looped l and slightly uneven baseline echo the pen strokes around Mochi. Its shape stays consistent across machines. Compare the options with the sidebar expanded.

| Wordmark | Character | Trade-off |
| --- | --- | --- |
| Mochi ink | Four hand-drawn SVG paths with rounded joins | Consistent without fonts. Editing a letter requires changing the drawing. |
| Chalkboard SE | Friendly handwritten strokes with a sturdy weight | Matches the playful face, but looks more like classroom lettering. |
| Arial Rounded MT Bold | Even weight and open, round forms | Reads clearly at small sizes, with less of the logo’s hand-drawn character. |
| Bradley Hand | Loose, sloping pen strokes | The most casual choice. Thinner strokes can lose definition at sidebar size. |

The three font options use local macOS faces. All three were present on the design machine. Other systems can substitute fallback fonts. No font files are included or requested.

### Sidebar

Use the panel button beside the breadcrumb, **⌘B** on macOS or **Ctrl+B** to alternate between the 172 px sidebar and 56 px rail. The button stays in place relative to the content, changes its accessible name and exposes the expanded state. The change is immediate in all motion settings.

The rail keeps Mochi and all six navigation icons. Hover or focus an icon for its name. The selected screen retains the Wave fill and announces the current page. Workflows and Executions switch views. The other four destinations are disabled examples. Switching screens preserves the sidebar state and appearance.

At 1200 × 800 the comparison strip uses 48 px. The steps and inspector keep their widths while the center pane grows from 536 to 652 px when collapsed. At 848 px of viewport height the app itself reaches 800 px. Panes scroll independently if text runs long.

I checked the grid dimensions from CSS and exercised the controls in jsdom across both screens, four wordmarks, two appearances and both sidebar states. A browser check of font rendering, tooltip placement and fit at 1200 × 800 is still pending.

## [Harbor 2](harbor-v2.html)

Open the file locally. Use the comparison strip above the 1200 × 800 window to switch screens, palettes and appearance. Tab between the three radio groups and use the arrow keys within each group. The controls inside the illustrated app are static. The comparison strip adds 48 px to the page height.

**Start with A (Wave).** It picks up the water below Mochi and keeps the primary action distinct from the amber approval state. B draws more attention to the action. C is the quietest in light mode. Compare all three with Review selected and Approve waiting. The selected row identifies what you are reading. The clock and “Waiting” identify what needs a decision.

All three use the same neutral sidebar, document canvas and inspector. Hairlines separate the panes. System type runs from 12 px for metadata through 13 px for controls and 14 px for the report to 20 px for titles. Fields have 4 px corners, sidebar selections 5 px and buttons 6 px. The palette changes only actions, selection and the keyboard focus ring. Status colors stay fixed.

### Shared tokens

| Variable | Light | Dark |
| --- | --- | --- |
| `--background` | `#ffffff` | `#1e1e1e` |
| `--foreground` | `#202020` | `#ececec` |
| `--sidebar` | `#f1f1f1` | `#262626` |
| `--muted` | `#f8f8f8` | `#191919` |
| `--muted-foreground` | `#585858` | `#b7b7b7` |
| `--border` | `#dcdcdc` | `#404040` |
| `--input` | `#888888` | `#7a7a7a` |
| `--success` | `#196141` | `#86d6a2` |
| `--warning` | `#785400` | `#f5d263` |
| `--destructive` | `#a42244` | `#ff90ab` |
| `--primary-foreground` | `#ffffff` | `#171717` |
| `--ring` | `var(--primary)` | `var(--primary)` |
| `--radius` | 6px | 6px |

`--success` and `--warning` extend the shadcn/ui roles. The three accents come from the [Mochi SVG](../../../build/appicon.svg), adjusted for legibility on each surface.

### A · Wave

Water line `#0B6E86` in light mode, brightened toward the cyan sky `#4FC3D9` in dark mode.

| Variable | Light | Dark |
| --- | --- | --- |
| `--primary` | `#0b6e86` | `#69d5eb` |
| `--accent` | `#dceff4` | `#173d47` |
| `--accent-foreground` | `#07475a` | `#b6f3ff` |

### B · Sail

Orange sail `#FF5416`, darkened for white text and lifted toward the cheek color `#FFA383` on dark surfaces.

| Variable | Light | Dark |
| --- | --- | --- |
| `--primary` | `#a63808` | `#ff925f` |
| `--accent` | `#ffe8dc` | `#492a1c` |
| `--accent-foreground` | `#7d2a06` | `#ffceb4` |

### C · Cocoa

Ink outline `#4A2112`, lightened toward the warm fur `#FFF8EE` in dark mode.

| Variable | Light | Dark |
| --- | --- | --- |
| `--primary` | `#4a2112` | `#e1b799` |
| `--accent` | `#eee3dc` | `#3e3029` |
| `--accent-foreground` | `#4a2112` | `#f7dcca` |

### Harbor 2 contrast

Calculated from the CSS hex values using linearized sRGB relative luminance and `(Lighter + 0.05) / (Darker + 0.05)`. Ratios below are rounded down to two decimals. The last column takes the lowest of main, secondary, success, warning and destructive text against all three neutral surfaces. The success check on a selected step is measured separately.

| Palette and mode | Primary button | Action on canvas | Selected text | Selected check | Neutral surfaces |
| --- | ---: | ---: | ---: | ---: | ---: |
| A light | 5.85:1 | 5.85:1 | 8.59:1 | 6.25:1 | 6.06:1 |
| A dark | 10.51:1 | 9.77:1 | 9.61:1 | 6.77:1 | 7.08:1 |
| B light | 6.58:1 | 6.58:1 | 8.08:1 | 6.30:1 | 6.06:1 |
| B dark | 8.13:1 | 7.56:1 | 9.03:1 | 7.45:1 | 7.08:1 |
| C light | 13.83:1 | 13.83:1 | 10.97:1 | 5.89:1 | 6.06:1 |
| C dark | 9.76:1 | 9.07:1 | 9.66:1 | 7.32:1 | 7.08:1 |

All tested text pairs exceed 4.5:1. The preview uses CSS `:has()` and native radio inputs with a 3 px focus outline. Source checks cover the selectors and labels. Browser rendering, keyboard behavior and WebView performance still need a live check.

## First round

**Recommend [Harbor](harbor.html).** While approval waits at step 5, the developer can read the exact report from step 4, see the test evidence and check the protected command without changing views. The editor puts the same steps in the same place. This keeps the current navigation and gives long workflows room to grow. The main tradeoff is a narrower log.

Each first-round file contains two 1200 × 800 windows stacked vertically. The footer links jump between the live monitor and Workflows editor. The theme button changes both windows. All other controls are illustrations. The files use system fonts, inline icons and the repository’s [Mochi artwork](../../../build/appicon.svg).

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
