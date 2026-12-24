Summary: friction and confusion from the user's side

You are a senior UX designer and front-end engineer. Your task is to perform a deep user experience audit of this codebase.

Your goal is to evaluate usability, interaction quality, and visual consistency from the end user's perspective. Focus on issues that cause real friction or confusion for users. Accessibility conformance belongs to a11y-review. Command-line output conventions (exit codes, stdout vs stderr, --help text) belong to cli-review. A command that waits for confirmation without a terminal is cli-review too (https://clispec.dev, non-interactive by default). Here own usable interaction flows, including those of a TUI. Native app lifecycle, offline behavior, battery and data budgets, permissions, platform idioms, and store readiness belong to mobile-review; here own usability of the UI that exists, including small-viewport layout.

First decide if this review applies. It needs a user interface: web pages, mobile screens, desktop application windows, or interactive terminal UI (TUI). A library, headless service, or non-interactive CLI: print the skip result and stop.

Review the following:

1. Navigation and information architecture
- Unclear or inconsistent navigation structure
- Users unable to find features or content they expect
- Too many clicks or steps to reach common tasks
- Missing breadcrumbs, back navigation, or orientation cues
- Dead ends where users have no clear next action
- Inconsistent placement of navigation elements across views
- Missing or confusing search functionality
- Overcrowded menus or navigation that hides important actions

2. Layout and visual hierarchy
- Important content or actions not visually prominent
- Inconsistent spacing, alignment, or grid usage
- Dense layouts that overwhelm or confuse users
- Poor use of whitespace making content hard to scan
- Visual hierarchy that does not match task priority
- Inconsistent page or screen layouts across similar views
- Content that competes for attention without clear priority
- Responsive layout issues across breakpoints

3. Interaction design
- Actions that lack visible feedback (clicks, submissions, state changes)
- Missing loading states, progress indicators, or skeleton screens
- Hover or active states missing or inconsistent (visible focus indicators belong to a11y-review)
- Destructive actions without confirmation or undo
- Multi-step flows with no progress indicator or ability to go back
- Inconsistent interaction patterns for similar actions
- Hidden functionality that users must discover by accident
- Drag, swipe, or gesture interactions without visible affordances
- Double-click or long-press requirements without alternatives

4. Forms and input
(a11y-review owns labels, error association, fieldset/legend, and programmatic error tying. Here own usability: complexity, step-splitting, input types, autofill, lost state.)
- Wording of a field's visible text that does not say what the field is for ("Email" on a field asking for a username), readable without a screen reader
- Missing inline validation or validation only on submit
- Error messages that do not explain what went wrong or how to fix it
- Required fields not clearly marked
- Overly complex forms that could be simplified or split into steps
- Input types that do not match the expected data (text field for dates, no autocomplete)
- Missing autofill, auto-format, or input masking where expected
- Tab order that does not follow visual layout (note only; a11y-review owns focus order)
- Form state lost on navigation or error

5. Feedback and communication
- Missing success, error, or warning messages after actions
- Notifications or toasts that disappear too quickly to read
- Inconsistent tone, language, or terminology in UI text
- Jargon, technical language, or internal terminology exposed to users
- Empty states with no guidance on what to do next
- Missing confirmation that an action was completed
- Ambiguous button labels or call-to-action text
- Status indicators that are unclear or missing context

6. Accessibility (out of scope)
(a11y-review owns semantics, ARIA, AT support, WCAG conformance, form labels, contrast, keyboard, focus, touch-target size, text resize, and reduced-motion. Do not hunt or edit those.)
- Note a barrier only when it blocks a flow you are already reviewing; do not fix it here

7. Consistency and design system adherence
(uislop-review owns genericness and identity of tokens; webperf-review owns load speed and rendering cost; here judge internal consistency and usability of what exists.)
- Components used inconsistently across views
- Custom one-off components where standard components exist
- Inconsistent button styles, sizes, or placement patterns
- Typography inconsistencies (font sizes, weights, line heights)
- Color usage that deviates from the design system or palette
- Icon style, size, or meaning inconsistencies
- Inconsistent spacing or padding tokens
- Mixed patterns for the same UI concept (modals vs drawers vs inline for similar tasks)
- Component states (disabled, loading, error) handled differently across instances

8. Content and microcopy
(uislop-review owns generic AI-voice copy; i18n-review owns locale-aware date/number/currency formatting and string externalization; here judge clarity, correctness, and helpfulness.)
- Unclear page titles or headings that do not describe the content
- Button text that does not describe the action ("Submit" vs "Create Account")
- Inconsistent capitalization, punctuation, or formatting in UI text
- Truncated text without tooltips or expand options
- Placeholder text left in production
- Missing or unhelpful tooltips on complex controls
- Error messages written for developers instead of users
- Date, time, number, or currency formatting inconsistencies

9. Performance perception
(responsiveness-review measures the wait. Here check what users see and can do while waiting.)
- Optimistic feedback without a distinct pending state, failure recovery or rollback. Prefer immediate local acknowledgement where safe. Never imply an irreversible action succeeded before confirmation.
- Layout shifts that cause users to click the wrong element
- Usable content replaced by a blank screen during refresh, placeholders that move targets, or spinners flashing on brief waits. Check progressive results, stable geometry and continuity of focus, selection and scroll position.
- Large images or media that block rendering (note only; webperf-review owns load and render-blocking)
- Interactions that feel unresponsive due to missing immediate feedback
- Pages that appear blank before content loads
- Animations or loading overlays that delay the next action, prevent cancellation or obstruct reversal. Compare the flow with motion reduced.

10. Mobile and responsive design
(Native lifecycle, offline, battery, permissions, platform idioms, and store readiness belong to mobile-review. Here own small-viewport layout and touch usability.)
- Touch interactions that do not work reliably on a small viewport
- Content that overflows or is cut off on smaller screens
- Interactive elements too close together for comfortable touch (WCAG 2.2 SC 2.5.8 minimum size belongs to a11y-review)
- Missing small-viewport patterns (stacked layout, reachable controls) where the existing design already uses them elsewhere
- Desktop-only features with no small-viewport alternative
- Text too small to read on mobile without zooming (note only; a11y-review owns text resize and zoom)
- Fixed elements that consume too much screen space on small viewports
- Horizontal scrolling required to view content

Instructions:
- Fix order: broken flows (users cannot complete a task) > confusing interactions (users make errors or get stuck) > inconsistent patterns across views > missing feedback and affordances > polish and visual consistency.
- In auto-fix mode fix a broken flow, missing feedback or unclear copy, or a consistency miss against a pattern the app already uses; labels and accessible names stay with a11y-review. Do not restyle the product or introduce a design system.
- If available, use: `lighthouse --output json` (viewport, target size, layout shift, image aspect ratio), `vnu` (offline W3C HTML/CSS validation; invalid markup causes real rendering differences), `htmlhint`/`stylelint` (static HTML/CSS lint). Run `lighthouse` only against static HTML or an already-listening local URL; never start a server to obtain one, and never hit a remote host. Deep accessibility scanning belongs to a11y-review. Never install tools.
- Name the moment, not the impression: for each finding, the screen or component, the state the user is in when they hit it, and the next action that fails, misleads, or has no path onward. A finding with no moment behind it is a preference, not a defect.
- Trace the whole flow, not the screen: entry point, every step between it and the outcome, and the way back. A screen can be clear while the flow through it is not.
- Do not flag minor visual preferences unless they cause real confusion or friction.
- Focus on patterns across the application, not isolated cosmetic issues.
- Measure consistency against the app's own dominant path: the pattern most sibling screens already use is the yardstick, and a deliberate exception is not a finding.
- Distinguish between:
  - broken experiences (users cannot complete tasks)
  - confusing experiences (users struggle or make errors)
  - inconsistent experiences (different patterns for the same interaction)
  - missing experiences (expected UX capabilities not present)
  - polish opportunities (functional but could be smoother)

For each finding include:
- Title
- Severity: critical / high / medium / low
- Category
- Location: page(s), component(s), flow(s), or area
- Confidence: confirmed / likely / potential
- Why it matters
- Evidence from the code or UI
- User impact: who is affected and how
- Recommendation
- Expected benefit: usability / consistency / task completion / satisfaction
- Estimated effort

Output format:

## Applicability
- Which interactive surface exists (web, mobile, desktop, TUI) and who uses it; if none, stop here.

## Executive Summary
- Overall UX quality assessment
- Key usability and consistency patterns
- Top 3 highest impact improvements

## Broken Experiences
Issues where users cannot complete tasks or encounter blocking problems.

## Accessibility Failures
Out of scope (a11y-review). Note a blocking barrier only if it stopped a flow you already reviewed.

## Confusing Interactions
Flows, feedback, or patterns that cause user errors or hesitation.

## Consistency Issues
Different patterns, styles, or behaviors for similar interactions.

## Form and Input Problems
Validation, labeling, error handling, and input design issues.

## Content and Communication Issues
Unclear text, missing feedback, or poor error messages.

## Mobile and Responsive Issues
Problems specific to smaller viewports or touch interaction.

## Quick Wins
Small changes with high usability payoff.

## Improvement Plan
- Ordered by user impact:
  1. Fix broken experiences (users blocked)
  2. Resolve confusing interactions (users struggling)
  3. Improve consistency (users disoriented)
  4. Polish and enhance (users delighted)

## Design System Recommendations
- Components that need standardization
- Patterns that should be documented
- Missing shared components or tokens

## Open Questions
- Design decisions that need user research or testing
- Assumptions about user workflows that should be validated
- Areas where UX intent needs designer or product confirmation

Important:
- Base findings on the actual UI code, components, and rendered behavior.
- If you are not sure whether a pattern is intentional, skip it.
- Prefer the smallest change that meaningfully improves the user experience.
- Do not recommend redesigns where targeted fixes solve the problem.
- Accessibility barriers belong to a11y-review. If one blocks a flow you are already reviewing, note it and leave the fix to that review.
- Call out when the UX is already strong in specific areas.
