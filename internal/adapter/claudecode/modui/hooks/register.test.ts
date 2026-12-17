import type { On, RenderElement } from 'claude-code'
import { expect, test } from 'claude-code/testing'

const SURFACES = ['terminal', 'desktop', 'vscode', 'mobile'] as const

const REPLY = `<argus-message id="home:m-1a2b3c4d" kind="reply" from="worker-api" session="home:argus:%5" reply-to="m-00000001">
All tests pass.
</argus-message>

Reply to a message with the argus \`reply_to_message\` tool (message_id is the message's id), or: argus session reply <id> "<answer>"`

const NOTICE = `<argus-message id="m-5e6f7a8b" kind="interaction" from="argus" child="worker-db" child-session="home:argus:%7">
worker-db (home:argus:%7) asks for permission:
Tool: Bash
Input: {
  "cmd": "rm -rf build"
}
</argus-message>`

// argus delivers each message with $.prompt.submit, so the row's origin is
// argus's own; the hook must live outside argus for it to run at all.
// The terminal is fullscreen unless a test says otherwise: only there does it
// report clicks.
function userMessage(surface: (typeof SURFACES)[number], text: string, isExpanded = false, isFullscreen = true) {
  return {
    plugin: 'argus-ui', surface, component: 'UserMessage', requestId: 'row-1',
    viewport: { columns: 120, rows: 40, isFullscreen },
    props: { text, origin: { kind: 'plugin', name: 'argus', asUser: true }, isExpanded },
  } as const
}

// Stands for the engine's own row, so a row the mod leaves is told apart.
function engineRow(on: On) {
  on('ui.render', ($, e) => {
    const { Text } = $.ui.resolve(e)
    return h(Text, null, 'engine') as RenderElement
  })
}

test('expanded, an argus message row draws each block whole, not the raw tags', async ($, on) => {
  engineRow(on)
  for (const surface of SURFACES) {
    const ui = await $.ui.mount(userMessage(surface, `${REPLY.split('\n\nReply')[0]}\n\n${NOTICE}\n\nfooter`, true))
    expect((await ui.find({ type: 'Text', text: /argus · 2 messages/ }))).toBeDefined()
    expect((await ui.find({ type: 'Text', text: /^●$/ }))?.props).toMatchObject({ color: 'success' })
    expect((await ui.find({ type: 'Text', text: /^worker-api$/ }))?.props).toMatchObject({ bold: true })
    expect((await ui.find({ type: 'Text', text: /^sent a reply$/ }))).toBeDefined()
    expect((await ui.find({ type: 'Text', text: /^home:argus:%5$/ }))?.props).toMatchObject({ dimColor: true })
    expect((await ui.find({ type: 'Text', text: /^home:m-1a2b3c4d$/ }))?.props).toMatchObject({ dimColor: true })
    expect((await ui.find({ type: 'Markdown', text: /^All tests pass\.$/ }))).toBeDefined()
    expect((await ui.find({ type: 'Text', text: /^needs input$/ }))).toBeDefined()
    expect((await ui.find({ type: 'Text', text: /^worker-db$/ }))).toBeDefined()
    expect((await ui.find({ type: 'Text', text: /^home:argus:%7$/ }))).toBeDefined()
    expect((await ui.find({ type: 'Text', text: /^Tool: Bash$/ }))).toBeDefined()
    expect((await ui.find({ type: 'Text', text: /^ {2}"cmd": "rm -rf build"$/ }))).toBeDefined()
    expect(await ui.find({ type: 'Text', text: /<argus-message|footer|engine/ })).toBeUndefined()
    expect(await ui.find({ type: 'Markdown', text: /<argus-message|footer|Tool: Bash/ })).toBeUndefined()
    expect(await ui.find({ type: 'Button' })).toBeUndefined()
    const frames = (await ui.findAll({ type: 'Box' })).filter(b => b.props.borderStyle === 'round')
    expect(frames.map(b => b.props.borderColor)).toEqual(['success', 'permission'])
    await ui.unmount()
  }
})

test('folded, each argus message is one framed line: who, what they did, a preview', async ($, on) => {
  engineRow(on)
  for (const surface of SURFACES) {
    const ui = await $.ui.mount(userMessage(surface, `${REPLY.split('\n\nReply')[0]}\n\n${NOTICE}\n\nfooter`))
    expect((await ui.find({ type: 'Text', text: /argus · 2 messages/ }))).toBeDefined()
    const frames = (await ui.findAll({ type: 'Box' })).filter(b => b.props.borderStyle === 'round')
    expect(frames.map(b => b.props.borderColor)).toEqual(['success', 'permission'])
    const heads = (await ui.findAll({ type: 'Text' })).filter(t => t.props.wrap === 'truncate-end')
    expect(heads.map(t => t.text)).toEqual([
      '● worker-api sent a reply  ·  All tests pass.',
      '● worker-db needs input  ·  worker-db (home:argus:%7) asks for permission:',
    ])
    expect(await ui.find({ type: 'Markdown' })).toBeUndefined()
    expect(await ui.find({ type: 'Text', text: /Tool: Bash|home:m-1a2b3c4d|<argus-message|footer|engine/ })).toBeUndefined()
    expect((await ui.findAll({ type: 'Button' })).map(b => b.props.key)).toEqual(['argus:0', 'argus:1'])
    await ui.unmount()
  }
})

test('a folded preview drops markdown marks', async ($, on) => {
  engineRow(on)
  const ui = await $.ui.mount(userMessage('terminal', `<argus-message id="m-1" kind="task" from="lead">\n\n## **Review** the \`fix\` branch\n- one\n</argus-message>`))
  expect((await ui.find({ type: 'Text', text: /^ {2}· {2}/ }))?.text).toBe('  ·  Review the fix branch')
  await ui.unmount()
})

test('a folded preview skips code fences and lines without words, and drops links and emphasis', async ($, on) => {
  engineRow(on)
  for (const [body, want] of [
    ['```go\nfunc main() {}\n```', 'func main() {}'],
    ['---\n\nFix *this* [bug](https://x) in snake_case_name', 'Fix this bug in snake_case_name'],
  ]) {
    const ui = await $.ui.mount(userMessage('terminal', `<argus-message id="m-1" kind="task" from="lead">\n${body}\n</argus-message>`))
    expect((await ui.find({ type: 'Text', text: /^ {2}· {2}/ }))?.text).toBe(`  ·  ${want}`)
    await ui.unmount()
  }
})

test('a single argus message has no count line', async ($, on) => {
  engineRow(on)
  const ui = await $.ui.mount(userMessage('terminal', REPLY, true))
  expect(await ui.find({ type: 'Text', text: /messages/ })).toBeUndefined()
  expect(await ui.find({ type: 'Markdown', text: /^All tests pass\.$/ })).toBeDefined()
  await ui.unmount()
})

test('a message body is drawn as markdown, whole', async ($, on) => {
  engineRow(on)
  const body = '**Purpose**\nAdds things.\n\n- one\n- two'
  const ui = await $.ui.mount(userMessage('terminal', `<argus-message id="m-1" kind="task" from="lead" session="home:argus:%1">\n${body}\n</argus-message>`, true))
  expect((await ui.find({ type: 'Markdown' }))?.text).toBe(body)
  expect((await ui.find({ type: 'Text', text: /^●$/ }))?.props).toMatchObject({ color: 'suggestion' })
  expect(await ui.find({ type: 'Text', text: /^sent a task$/ })).toBeDefined()
  await ui.unmount()
})

test('an unknown kind is drawn by its name, as plain text', async ($, on) => {
  engineRow(on)
  const ui = await $.ui.mount(userMessage('terminal', `<argus-message id="m-1" kind="later_kind" from="argus">\n*x*\n</argus-message>`, true))
  expect(await ui.find({ type: 'Text', text: /^sent a later_kind$/ })).toBeDefined()
  expect((await ui.find({ type: 'Text', text: /^●$/ }))?.props).toMatchObject({ color: 'subtle' })
  expect(await ui.find({ type: 'Text', text: /^\*x\*$/ })).toBeDefined()
  expect(await ui.find({ type: 'Markdown' })).toBeUndefined()
  await ui.unmount()
})

test('other prompts keep the engine row, folded and expanded', async ($, on) => {
  engineRow(on)
  for (const ui of [
    await $.ui.mount(userMessage('terminal', 'fix the bug')),
    await $.ui.mount({ ...userMessage('terminal', 'fix the bug', true), requestId: 'row-2' }),
  ]) {
    expect((await ui.find({ type: 'Text', text: /engine/ }))?.text).toBe('engine')
    await ui.unmount()
  }
})

test('a body keeps its own entities; only escaped closing tags are restored', async ($, on) => {
  engineRow(on)
  const text = `<argus-message id="m-1" kind="text" from="w" session="home:argus:%1">
a &lt; b &amp; c&lt;/argus-message>d
</argus-message>`
  const ui = await $.ui.mount(userMessage('terminal', text, true))
  expect(await ui.find({ type: 'Markdown', text: /^a &lt; b &amp; c<\/argus-message>d$/ })).toBeDefined()
  await ui.unmount()
})

test('a notice line that looks like a tag is drawn as written', async ($, on) => {
  engineRow(on)
  const text = `<argus-message id="m-1" kind="interaction" from="argus" child="w" child-session="home:argus:%1">
<tool>x</tool>
</argus-message>`
  const ui = await $.ui.mount(userMessage('terminal', text, true))
  expect(await ui.find({ type: 'Text', text: /^<tool>x<\/tool>$/ })).toBeDefined()
  await ui.unmount()
})

test('an interaction_ended message says closed a prompt', async ($, on) => {
  engineRow(on)
  const ui = await $.ui.mount(userMessage('terminal', `<argus-message id="m-1" kind="interaction_ended" from="argus">\nx\n</argus-message>`, true))
  expect(await ui.find({ type: 'Text', text: /^closed a prompt$/ })).toBeDefined()
  await ui.unmount()
})

test('a click on a frame mark opens that frame alone, and a click on it again folds it', async ($, on) => {
  engineRow(on)
  const ui = await $.ui.mount(userMessage('terminal', `${REPLY.split('\n\nReply')[0]}\n\n${NOTICE}`))
  expect((await ui.find({ type: 'Button', key: 'argus:0' }))?.props).toMatchObject({ label: '›' })
  await ui.press({ key: 'argus:0' })
  expect(await ui.find({ type: 'Markdown', text: /^All tests pass\.$/ })).toBeDefined()
  expect(await ui.find({ type: 'Text', text: /^home:m-1a2b3c4d$/ })).toBeDefined()
  expect((await ui.find({ type: 'Button', key: 'argus:0' }))?.props).toMatchObject({ label: '⌄' })
  expect((await ui.find({ type: 'Button', key: 'argus:1' }))?.props).toMatchObject({ label: '›' })
  expect(await ui.find({ type: 'Text', text: /Tool: Bash/ })).toBeUndefined()
  await ui.press({ key: 'argus:0' })
  expect(await ui.find({ type: 'Markdown' })).toBeUndefined()
  expect(await ui.find({ type: 'Text', text: /^home:m-1a2b3c4d$/ })).toBeUndefined()
  expect((await ui.find({ type: 'Button', key: 'argus:0' }))?.props).toMatchObject({ label: '›' })
  await ui.unmount()
})

test('blocks without an id, or with one id, toggle apart, in their own row alone', async ($, on) => {
  engineRow(on)
  const block = `<argus-message kind="text" from="w">\nhello\n</argus-message>`
  const text = `${block}\n\n${block}`
  const ui = await $.ui.mount(userMessage('terminal', text))
  const other = await $.ui.mount({ ...userMessage('terminal', text), requestId: 'row-2' })
  await ui.press({ key: 'argus:1' })
  expect((await ui.findAll({ type: 'Button' })).map(b => b.props.label)).toEqual(['›', '⌄'])
  expect((await other.findAll({ type: 'Button' })).map(b => b.props.label)).toEqual(['›', '›'])
  await ui.unmount()
  await other.unmount()
})

test('the main-screen terminal draws no mark: it reports no clicks', async ($, on) => {
  engineRow(on)
  const ui = await $.ui.mount(userMessage('terminal', REPLY, false, false))
  expect(await ui.find({ type: 'Button' })).toBeUndefined()
  expect((await ui.findAll({ type: 'Text' })).filter(t => t.props.wrap === 'truncate-end').map(t => t.text))
    .toEqual(['● worker-api sent a reply  ·  All tests pass.'])
  await ui.unmount()
})
