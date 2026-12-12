/**
 * The drop-in chat's look: Uplink's own (dark grounds, panels by tone, the ink as the accent), in light or dark, every
 * colour and the corners and font open to the page through `--uplink-*` properties set on the element.
 */
const dark = `
  --bg: var(--uplink-bg, #040406);
  --panel: var(--uplink-panel, #0d0d12);
  --panel-2: var(--uplink-panel-2, #121219);
  --mist: var(--uplink-mist, rgba(255, 255, 255, .06));
  --ink: var(--uplink-ink, #ffffff);
  --ink-2: var(--uplink-ink-2, rgba(255, 255, 255, .74));
  --ink-3: var(--uplink-ink-3, rgba(255, 255, 255, .5));
  --line: var(--uplink-line, rgba(255, 255, 255, .12));
  --line-2: var(--uplink-line-2, rgba(255, 255, 255, .22));
  --accent: var(--uplink-accent, #ffffff);
  --on-accent: var(--uplink-on-accent, #040406);
  --danger: var(--uplink-danger, #ff7a6e);
  color-scheme: dark;`;

const light = `
  --bg: var(--uplink-bg, #ffffff);
  --panel: var(--uplink-panel, #f5f5f2);
  --panel-2: var(--uplink-panel-2, #ecece8);
  --mist: var(--uplink-mist, rgba(5, 5, 7, .05));
  --ink: var(--uplink-ink, #050507);
  --ink-2: var(--uplink-ink-2, rgba(5, 5, 7, .74));
  --ink-3: var(--uplink-ink-3, rgba(5, 5, 7, .52));
  --line: var(--uplink-line, rgba(5, 5, 7, .13));
  --line-2: var(--uplink-line-2, rgba(5, 5, 7, .24));
  --accent: var(--uplink-accent, #050507);
  --on-accent: var(--uplink-on-accent, #ffffff);
  --danger: var(--uplink-danger, #c8372c);
  color-scheme: light;`;

export const css = `
:host {
  ${dark}
  --radius: var(--uplink-radius, 10px);
  --radius-sm: var(--uplink-radius-sm, 6px);
  --font: var(--uplink-font, ui-sans-serif, system-ui, -apple-system, 'Segoe UI', Roboto, 'Helvetica Neue', Arial, sans-serif);
  display: block;
  height: 480px;
  min-height: 240px;
  contain: content;
}
:host([theme="light"]) { ${light} }
@media (prefers-color-scheme: light) { :host(:not([theme="dark"])) { ${light} } }
:host([hidden]) { display: none; }
* { box-sizing: border-box; }
[hidden] { display: none !important; }

.frame {
  height: 100%; display: flex; flex-direction: column; position: relative; overflow: hidden;
  background: var(--bg); color: var(--ink); border: 1px solid var(--line); border-radius: var(--radius);
  font: 14px/1.45 var(--font); -webkit-font-smoothing: antialiased;
}
button, input, textarea { font: inherit; color: inherit; }
button { cursor: pointer; }
button:focus-visible, a:focus-visible, input:focus-visible, textarea:focus-visible { outline: 2px solid var(--ink); outline-offset: 1px; }
a { color: var(--ink); text-decoration-color: var(--ink-3); text-underline-offset: .18em; }
a:hover { text-decoration-color: var(--ink); }
svg { width: 14px; height: 14px; flex: none; fill: none; stroke: currentColor; stroke-width: 1.8; stroke-linecap: round; stroke-linejoin: round; }

/* The top: the space, how many are here, and a way into the app. */
header { display: flex; align-items: center; gap: 10px; padding: 10px 12px 10px 14px; border-bottom: 1px solid var(--line); background: var(--panel); }
:host([header="off"]) header { display: none; }
.title { min-width: 0; flex: 1; display: flex; align-items: baseline; gap: 8px; }
.title b { font-weight: 600; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.here { color: var(--ink-3); font-size: 12px; white-space: nowrap; display: inline-flex; align-items: center; gap: 5px; }
.here::before { content: ''; width: 6px; height: 6px; border-radius: 50%; background: var(--ink-3); }
.here.on::before { background: var(--ink); }
.open { display: inline-flex; align-items: center; gap: 5px; font-size: 12px; color: var(--ink-2); text-decoration: none; padding: 4px 8px; border: 1px solid var(--line); border-radius: var(--radius-sm); white-space: nowrap; }
.open:hover { color: var(--ink); border-color: var(--line-2); }

/* A line under the top while something is wrong or on its way. */
.status { display: flex; align-items: center; justify-content: center; gap: 8px; padding: 6px 12px; font-size: 12px; color: var(--ink-2); background: var(--panel-2); border-bottom: 1px solid var(--line); text-align: center; }
.status button { background: none; border: 1px solid var(--line-2); border-radius: var(--radius-sm); padding: 2px 8px; font-size: 12px; }

/* The messages. */
.list { flex: 1; min-height: 0; overflow-y: auto; overscroll-behavior: contain; padding: 6px 0 4px; scrollbar-width: thin; scrollbar-color: var(--line-2) transparent; }
.empty { margin: auto; padding: 32px 20px; text-align: center; color: var(--ink-3); font-size: 13px; }
.earlier { display: block; margin: 4px auto 8px; background: none; border: 1px solid var(--line); border-radius: 999px; padding: 3px 12px; font-size: 12px; color: var(--ink-2); }
.day { display: flex; align-items: center; gap: 10px; margin: 14px 14px 6px; color: var(--ink-3); font-size: 11px; letter-spacing: .02em; }
.day::before, .day::after { content: ''; flex: 1; height: 1px; background: var(--line); }
.row { position: relative; padding: 1px 14px; }
.row.head { margin-top: 10px; }
.row:hover, .row.picked { background: var(--mist); }
.row.flash { background: var(--line); transition: background .6s; }
.who { display: flex; align-items: baseline; gap: 6px; min-width: 0; }
.name { font-weight: 600; font-size: 13px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.tag { font-size: 10px; line-height: 1; padding: 2px 5px; border: 1px solid var(--line-2); border-radius: 4px; color: var(--ink-2); white-space: nowrap; align-self: center; }
.time { font-size: 11px; color: var(--ink-3); white-space: nowrap; }
.text { white-space: pre-wrap; overflow-wrap: anywhere; }
.edited { font-size: 11px; color: var(--ink-3); margin-left: 4px; }
.held { font-size: 11px; color: var(--ink-3); margin-left: 6px; padding: 0 6px; border: 1px solid var(--rule-2, var(--ink-3)); border-radius: 999px; white-space: nowrap; }
.quote { display: flex; gap: 4px; align-items: baseline; max-width: 100%; margin: 2px 0 1px; padding: 0 0 0 8px; border: 0; border-left: 2px solid var(--line-2); background: none; color: var(--ink-2); font-size: 12px; text-align: left; overflow: hidden; }
.quote b { font-weight: 600; white-space: nowrap; }
.embed { --embed-accent: var(--line-2); max-width: min(100%, 420px); margin: 4px 0 2px; padding: 8px 10px; border: 1px solid var(--line); border-left: 3px solid var(--embed-accent); border-radius: var(--radius-sm); background: var(--panel); display: grid; gap: 6px; }
.embed.own { padding: 0; border: 0; background: none; display: block; }
.embed-head { display: flex; flex-direction: column; align-items: flex-start; gap: 1px; padding: 0; border: 0; background: none; color: var(--ink); font: inherit; text-align: left; cursor: pointer; }
.embed-head b { font-weight: 600; overflow-wrap: anywhere; }
.embed-head:hover b { text-decoration: underline; }
.embed-host { color: var(--ink-3); font-size: 11px; }
.embed-text { color: var(--ink-2); white-space: pre-wrap; overflow-wrap: anywhere; }
.embed-fields { display: grid; grid-template-columns: repeat(auto-fill, minmax(96px, 1fr)); gap: 6px 12px; margin: 0; }
.embed-fields dt { color: var(--ink-3); font-size: 11px; }
.embed-fields dd { margin: 0; font-weight: 600; font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.embed-actions .embed-host { margin-left: 6px; color: inherit; font-weight: 400; opacity: .7; }
.embed-actions { display: flex; flex-wrap: wrap; gap: 6px; }
.embed-actions button { padding: 5px 10px; border: 1px solid var(--line-2); border-radius: var(--radius-sm); background: var(--panel-2); color: var(--ink); font: inherit; font-size: 12px; font-weight: 600; cursor: pointer; }
.embed-actions button:first-child { background: var(--accent); color: var(--on-accent); border-color: var(--accent); }
.embed-foot { color: var(--ink-3); font-size: 11px; }
.quote span { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; min-width: 0; }

/* What can be done to a message, over its corner while it is pointed at or tapped. */
.acts { position: absolute; right: 10px; top: -12px; display: none; gap: 2px; padding: 2px; background: var(--panel); border: 1px solid var(--line); border-radius: var(--radius-sm); z-index: 1; }
.row:hover .acts, .row.picked .acts, .row:focus-within .acts { display: flex; }
.row.head:first-child .acts, .list > .row:first-child .acts { top: 2px; }
.acts button { display: inline-flex; align-items: center; gap: 4px; background: none; border: 0; border-radius: 4px; padding: 3px 6px; font-size: 12px; color: var(--ink-2); }
.acts button:hover { background: var(--mist); color: var(--ink); }
.acts button.danger:hover, .acts button.sure { color: var(--danger); }

/* A thread: the way into one under its message, and the bar over it while it is open. */
.thread-link { display: inline-flex; align-items: center; gap: 5px; margin: 5px 0 2px; padding: 3px 9px; border: 1px solid var(--line); border-radius: 999px; background: none; color: var(--ink-2); font-size: 12px; }
.thread-link:hover { color: var(--ink); border-color: var(--line-2); }
.threadbar { display: flex; align-items: center; gap: 10px; padding: 6px 12px 6px 8px; border-bottom: 1px solid var(--line); background: var(--panel-2); font-size: 12px; color: var(--ink-2); min-width: 0; }
.threadbar span { flex: 1; min-width: 0; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.back { display: inline-flex; align-items: center; gap: 4px; background: none; border: 1px solid var(--line); border-radius: var(--radius-sm); padding: 2px 8px 2px 6px; font-size: 12px; color: var(--ink); }
.back:hover { border-color: var(--line-2); }
.divider { margin-top: 12px; }

/* Feed: each post a card of its own, its comments a click away. */
:host([mode="feed"]) .list { padding: 6px 10px 4px; }
:host([mode="feed"]) .day { margin: 12px 4px 8px; }
:host([mode="feed"]) .row.post { margin: 0 0 10px; padding: 10px 12px; border: 1px solid var(--line); border-radius: var(--radius); background: var(--panel); }
:host([mode="feed"]) .row.post:hover, :host([mode="feed"]) .row.post.picked { background: var(--panel); border-color: var(--line-2); }
:host([mode="feed"]) .row.post .who { margin-bottom: 2px; }
:host([mode="feed"]) .row.post .acts { top: 6px; right: 8px; }
:host([mode="feed"]) .row:not(.post) { padding: 1px 4px; border-radius: var(--radius-sm); }

/* Live: one line a message, as under a stream. */
:host([mode="live"]) .row { padding: 3px 12px; margin: 0; }
:host([mode="live"]) .row .name { font-size: 13px; margin-right: 6px; display: inline; }
:host([mode="live"]) .row .tag { margin-right: 6px; display: inline-block; vertical-align: 1px; }
:host([mode="live"]) .row .text { display: inline; }

.typing { min-height: 20px; padding: 2px 14px 0; font-size: 12px; color: var(--ink-3); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.pill { position: absolute; left: 50%; transform: translateX(-50%); bottom: 8px; display: inline-flex; align-items: center; gap: 6px; padding: 4px 12px; border-radius: 999px; border: 0; background: var(--accent); color: var(--on-accent); font-size: 12px; font-weight: 600; box-shadow: 0 6px 20px -8px rgba(0, 0, 0, .6); }
.body { position: relative; flex: 1; min-height: 0; display: flex; flex-direction: column; }

/* Writing. */
.composer { border-top: 1px solid var(--line); padding: 8px 10px 10px; background: var(--bg); }
.context { display: flex; align-items: center; gap: 8px; margin: 0 2px 6px; font-size: 12px; color: var(--ink-2); min-width: 0; }
.context span { flex: 1; min-width: 0; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.x { background: none; border: 0; padding: 2px; color: var(--ink-3); display: inline-flex; border-radius: 4px; }
.x:hover { color: var(--ink); background: var(--mist); }
.write { display: flex; gap: 8px; align-items: flex-end; }
textarea, input[type="text"] { flex: 1; min-width: 0; resize: none; border: 1px solid var(--line); background: var(--panel); border-radius: 8px; padding: 8px 10px; font-size: 14px; line-height: 1.4; max-height: 132px; }
textarea::placeholder, input::placeholder { color: var(--ink-3); }
textarea:focus, input[type="text"]:focus { outline: none; border-color: var(--line-2); }
.send { flex: none; height: 36px; padding: 0 14px; border: 0; border-radius: 8px; background: var(--accent); color: var(--on-accent); font-weight: 600; font-size: 13px; }
.send:disabled { opacity: .4; cursor: default; }
.as { margin: 6px 2px 0; font-size: 11px; color: var(--ink-3); display: flex; gap: 6px; align-items: center; }
.as button { background: none; border: 0; padding: 0; color: var(--ink-2); text-decoration: underline; text-decoration-color: var(--line-2); text-underline-offset: .2em; font-size: 11px; }
.ask { margin: 0 2px 6px; font-size: 12px; color: var(--ink-2); }
.notice { padding: 6px 4px; text-align: center; color: var(--ink-2); font-size: 13px; }
.notice button { margin-left: 6px; background: none; border: 1px solid var(--line-2); border-radius: var(--radius-sm); padding: 2px 8px; font-size: 12px; }
.err { margin: 6px 2px 0; font-size: 12px; color: var(--danger); }
.brand { margin: 6px 2px 0; font-size: 11px; color: var(--ink-3); text-align: right; }
.brand a { color: var(--ink-3); text-decoration: none; }
.brand a:hover { color: var(--ink-2); }
`;
