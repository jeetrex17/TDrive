const levels = Array.from({ length: 101 }, (_, value) => `.level-${value}{--level:${value}%}`).join("");

export const styles = `
:root {
  color-scheme: dark;
  --canvas: #0e171c;
  --panel: #121e24;
  --raised: #18272f;
  --edge: #2d404b;
  --grid: #223640;
  --text: #e7f0f2;
  --muted: #a1b6bf;
  --blue: #2aabee;
  --mint: #81d9bf;
  --font: system-ui, -apple-system, "Segoe UI", sans-serif;
  --mono: ui-monospace, "SF Mono", Menlo, monospace;
}
* { box-sizing: border-box; }
body {
  margin: 0; background: var(--canvas); color: var(--text);
  font: .94rem/1.55 var(--font); font-variant-numeric: tabular-nums;
}
a { color: inherit; }
:where(a, button, select, summary, [tabindex]):focus-visible {
  outline: 2px solid var(--blue); outline-offset: 3px;
}
h1, h2, h3, p, figure { margin: 0; }
h1 { font-size: clamp(1.85rem, 5vw, 2.8rem); font-weight: 620; line-height: 1.1; letter-spacing: -.057em; }
h2 { font-size: 1.22rem; line-height: 1.25; letter-spacing: -.027em; font-weight: 660; }
h3 { font-size: .96rem; font-weight: 620; }
.wrap { max-width: 78rem; margin-inline: auto; padding-inline: clamp(1rem, 4vw, 3.25rem); }
.mast { border-bottom: 1px solid var(--edge); }
.mast-inner { display: flex; gap: 1rem; align-items: center; min-height: 4.2rem; }
.brand { font-size: 1rem; font-weight: 680; letter-spacing: -.02em; }
.mast-rule { width: 1px; height: 1rem; background: var(--edge); }
.section-links { display: flex; gap: .95rem; color: var(--muted); font-size: .82rem; }
.section-links a { text-decoration: none; }
.section-links a:hover { color: var(--text); }
main { padding-block: clamp(1.6rem, 5vw, 3.15rem) 2rem; }
.hero { display: flex; justify-content: space-between; align-items: end; gap: 1rem; flex-wrap: wrap; margin-bottom: 1.35rem; }
.note { color: var(--muted); font-size: .82rem; }
.hero .note { margin-top: .55rem; }
.ranges { display: flex; gap: .18rem; padding: .22rem; border: 1px solid var(--edge); background: var(--panel); border-radius: .52rem; }
.ranges a { padding: .52rem .72rem; color: var(--muted); border-radius: .32rem; text-decoration: none; font-size: .8rem; white-space: nowrap; }
.ranges a:hover, .ranges a[aria-current="page"] { background: var(--raised); color: var(--text); }
.ranges a[aria-current="page"] { box-shadow: inset 0 0 0 1px var(--edge); }
.overview { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: .75rem; margin: 0 0 .85rem; }
.stat { background: var(--panel); border: 1px solid var(--edge); border-radius: .65rem; padding: .75rem 1rem; min-width: 0; }
.stat:first-child { border-top-color: var(--blue); }
.stat dt, .stat small { color: var(--muted); font-size: .77rem; }
.stat dd { margin: .18rem 0 0; overflow-wrap: anywhere; }
.stat dd span { display: block; font-size: clamp(1.3rem, 3vw, 1.85rem); letter-spacing: -.045em; font-weight: 620; }
.group { margin: 1.75rem 0 0; }
.group-title { display: flex; align-items: baseline; gap: .75rem; flex-wrap: wrap; margin-bottom: .65rem; }
.cards { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: .8rem; }
.cards > .panel:last-child:nth-child(odd) { grid-column: 1 / -1; }
.panel { background: var(--panel); border: 1px solid var(--edge); border-radius: .75rem; min-width: 0; padding: clamp(.9rem, 2.1vw, 1.25rem); }
.panel-heading { display: flex; justify-content: space-between; align-items: baseline; flex-wrap: wrap; gap: .28rem .65rem; margin-bottom: .6rem; }
.panel-heading .note { font-size: .74rem; }
.legend { list-style: none; display: flex; flex-wrap: wrap; gap: .28rem .8rem; margin: .15rem 0 .55rem; padding: 0; color: var(--muted); font-size: .75rem; }
.legend li { display: flex; gap: .4rem; align-items: center; }
.swatch { width: .56rem; height: .56rem; border-radius: .1rem; background: var(--blue); }
.swatch.secondary { background: var(--mint); }
.chart-layout { display: grid; grid-template-columns: auto minmax(0, 1fr); gap: 0 .6rem; }
.scale { display: flex; flex-direction: column; justify-content: space-between; text-align: right; color: var(--muted); font: .69rem/1 var(--mono); }
.columns { height: 8.5rem; display: flex; align-items: end; gap: clamp(1px, .22vw, 4px); border-bottom: 1px solid var(--edge); background: repeating-linear-gradient(to top, transparent 0, transparent calc(50% - 1px), var(--grid) calc(50% - 1px), var(--grid) 50%); }
.primary-chart .columns { height: 12.6rem; }
.column { height: 100%; display: flex; flex: 1 1 0; gap: 1px; align-items: end; min-width: 0; }
.column .bar { flex: 1 1 0; height: max(1px, var(--level)); max-width: 4rem; background: var(--blue); border-radius: 2px 2px 0 0; }
.column .bar.secondary { background: var(--mint); }
.column .bar.missing { visibility: hidden; }
.axis { grid-column: 2; display: flex; justify-content: space-between; align-items: start; gap: .4rem; margin-top: .48rem; color: var(--muted); font: .69rem/1.25 var(--mono); }
.chart-empty { margin-top: .25rem; min-height: 5.2rem; display: grid; place-items: center; border: 1px dashed var(--edge); border-radius: .45rem; color: var(--muted); padding: .75rem; text-align: center; font-size: .8rem; }
.empty { border: 1px dashed var(--edge); border-radius: .65rem; padding: clamp(1.25rem, 4vw, 2rem); background: var(--panel); }
.empty p { margin-top: .4rem; color: var(--muted); }
details.data { margin-top: .85rem; color: var(--muted); font-size: .8rem; }
summary { cursor: pointer; width: fit-content; }
summary:hover { color: var(--text); }
.table-wrap { overflow: auto; max-height: 17rem; margin-top: .5rem; }
table { width: 100%; border-collapse: collapse; font-size: .8rem; }
th, td { border-bottom: 1px solid var(--edge); padding: .48rem .45rem; text-align: right; white-space: nowrap; font-weight: 450; }
th:first-child, td:first-child { text-align: left; }
thead th { position: sticky; top: 0; background: var(--panel); color: var(--muted); }
tbody th, td { color: var(--text); }
.breakdown-controls { display: flex; align-items: end; flex-wrap: wrap; gap: .55rem; margin: .1rem 0 .8rem; }
.breakdown-controls label { display: grid; gap: .22rem; font-size: .76rem; color: var(--muted); }
select, button { color: var(--text); background: var(--raised); border: 1px solid var(--edge); border-radius: .38rem; font: .83rem var(--font); min-height: 2.4rem; padding: .35rem .55rem; max-width: 100%; }
button { cursor: pointer; font-weight: 620; padding-inline: .8rem; }
button:hover { border-color: var(--blue); }
.rank-list { margin: .55rem 0 0; padding: 0; list-style: none; }
.rank-list li { display: grid; grid-template-columns: minmax(0, 1fr) auto; align-items: center; gap: .3rem .6rem; padding: .42rem 0; }
.rank-name { font-size: .85rem; font-weight: 580; overflow-wrap: anywhere; }
.rank-value { color: var(--muted); font: .72rem/1.3 var(--mono); text-align: right; white-space: nowrap; }
.rank-track { grid-column: 1 / -1; height: .32rem; border-radius: 100vw; background: var(--raised); }
.rank-fill { display: block; height: 100%; width: var(--level); border-radius: 100vw; background: var(--blue); }
footer { border-top: 1px solid var(--edge); color: var(--muted); font-size: .78rem; }
footer .wrap { padding-block: .85rem 1.4rem; }
@media (max-width: 46rem) {
  .overview { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .cards { grid-template-columns: minmax(0, 1fr); }
  .section-links { gap: .7rem; }
}
@media (max-width: 23rem) {
  .mast-rule, .section-links { display: none; }
  .breakdown-controls label { flex-basis: 100%; }
  .breakdown-controls select { width: 100%; }
}
${levels}
`;
