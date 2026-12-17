import { atom, read, update } from 'claude-code'
import type { Color, Register, RenderElement } from 'claude-code'

// A separate plugin from argus: Claude Code skips a plugin's hooks for what its
// own code raised, and argus submits the prompts these rows draw.
export const register: Register = on => {
  // argus types its messages as <argus-message> blocks for Claude to read; the
  // person sees them drawn, as the argus TUI draws them: folded, each message
  // is one framed line (who, what they did, a preview of the body); ctrl+o
  // unfolds each frame to the whole body, and a click on a frame's mark
  // unfolds that one.
  on('ui.render', { component: 'UserMessage' }, async ($, e, next) => {
    const blocks = argusMessages(e.props.text)
    if (blocks.length === 0) return next(e)
    const { Box, Text, Markdown, Button } = $.ui.resolve(e)
    // ctrl+o shows every frame whole, and the main-screen terminal reports no
    // clicks: neither draws a mark.
    const canToggle = !e.props.isExpanded && (e.surface !== 'terminal' || e.viewport?.isFullscreen === true)
    const rows = await Promise.all(blocks.map(async (b, i) => {
      const style = kindOf(b.kind)
      // By row and place in it: a message id can be absent, or in two rows.
      const open = atom({ plugin: 'argus-ui', key: 'open', id: `${e.requestId}:${i}` } as const, false)
      const isOpen = canToggle && await read($, open)
      const mark = !canToggle
        ? []
        : [h(Button, {
            key: `argus:${i}`, label: isOpen ? OPENED : FOLDED, plain: true, dimColor: true,
            onPress: () => update($, open, v => !v),
          })]
      const withMark = (heading: ReturnType<typeof h>) => mark.length === 0
        ? heading
        : h(Box, { flexDirection: 'row', gap: 1 }, h(Box, { flexGrow: 1, flexShrink: 1 }, heading), ...mark)
      const who = [
        h(Text, { color: style.color }, ICON),
        h(Text, { bold: true }, b.who),
        h(Text, null, style.verb),
      ]
      if (!e.props.isExpanded && !isOpen) {
        const preview = previewOf(b.body, style.markdown)
        const heading = h(Text, { wrap: 'truncate-end' },
          ...who.flatMap((t, i) => (i === 0 ? [t] : [' ', t])),
          ...(preview ? [h(Text, { dimColor: true }, `  ·  ${preview}`)] : []),
        )
        return h(Box, { borderStyle: 'round', borderColor: style.color, paddingX: 1 }, withMark(heading))
      }
      const heading = h(Box, { flexDirection: 'row', gap: 1 },
        ...who,
        ...(b.session ? [h(Text, { dimColor: true }, b.session)] : []),
        h(Text, { dimColor: true }, b.id),
      )
      // Notices carry tool input whose lines and indents Markdown would reflow.
      const body = style.markdown
        ? [h(Markdown, { text: b.body })]
        : b.body.split('\n').map(line => h(Text, null, line))
      return h(Box, { flexDirection: 'column', borderStyle: 'round', borderColor: style.color, paddingX: 1 }, withMark(heading), ...body)
    }))
    if (blocks.length > 1) rows.unshift(h(Text, { dimColor: true }, `argus · ${blocks.length} messages`))
    return h(Box, { flexDirection: 'column' }, ...rows) as RenderElement
  })
}

type ArgusMessage = { kind: string; who: string; session: string; id: string; body: string }
type KindStyle = { verb: string; color: Color; markdown: boolean }

const BLOCK = /<argus-message ([^>]*)>\n([\s\S]*?)\n<\/argus-message>/g
const ATTR = /([a-z-]+)="([^"]*)"/g

// The heading's mark, in the kind's color. A plain glyph: the terminal may
// have no Nerd Font for the argus TUI's robot.
const ICON = '●'

// The marks of a frame a click folds and opens.
const FOLDED = '›'
const OPENED = '⌄'

// What the heading's name did, as internal/tui/argus_band.go says it. Colors
// are theme keys, so they follow the person's theme.
const KIND: Record<string, KindStyle> = {
  text: { verb: 'sent a message', color: 'success', markdown: true },
  task: { verb: 'sent a task', color: 'suggestion', markdown: true },
  reply: { verb: 'sent a reply', color: 'success', markdown: true },
  interaction: { verb: 'needs input', color: 'permission', markdown: false },
  turn_ended: { verb: 'finished its turn', color: 'subtle', markdown: false },
  interaction_ended: { verb: 'closed a prompt', color: 'subtle', markdown: false },
}

function kindOf(kind: string): KindStyle {
  return KIND[kind] ?? { verb: `sent a ${kind}`, color: 'subtle', markdown: false }
}

// previewOf is the body's first non-blank line. Of markdown, it is the first
// line with a word that is not a code fence line, as the argus TUI shows it:
// without a heading's # marks, a list mark, emphasis and code marks, or a
// link's URL.
function previewOf(body: string, markdown: boolean): string {
  const lines = body.split('\n').map(l => l.trim())
  if (!markdown) return lines.find(l => l !== '') ?? ''
  const line = lines.find(l => !/^(```|~~~)/.test(l) && /[\p{L}\p{N}]/u.test(l)) ?? ''
  return line
    .replace(/^#{1,6}\s+/, '')
    .replace(/^(?:[-*+]|\d+[.)])\s+/, '')
    .replace(/!?\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/(\*\*|__|`)/g, '')
    .replace(/(^|\W)([*_])(\S(?:.*?\S)?)\2(?=\W|$)/g, '$1$3')
    .trim()
}

function unescape(s: string): string {
  return s.replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&quot;/g, '"').replace(/&amp;/g, '&')
}

// argusMessages parses the blocks internal/orch/render.go writes; the footer
// after the last block is Claude's and is left out.
function argusMessages(text: string): ArgusMessage[] {
  if (!text.startsWith('<argus-message ')) return []
  return [...text.matchAll(BLOCK)].map(([, attrs = '', body = '']) => {
    const a: Record<string, string | undefined> = Object.fromEntries(
      [...attrs.matchAll(ATTR)].map(([, k = '', v = '']) => [k, unescape(v)]),
    )
    return {
      kind: a.kind ?? '',
      who: a.child ?? a.from ?? '',
      session: (a.child ? a['child-session'] : a.session) ?? '',
      id: a.id ?? '',
      body: body.replaceAll('&lt;/argus-message>', '</argus-message>'),
    }
  })
}
