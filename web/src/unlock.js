// Only the current server answer can move a screw or declare the files ready.
// A local choice (recovery, or opening read-only) belongs to one revision.
import {call} from './api.js'
import {all, at, moment} from './format.js'
import {form, link, note, passwordField, problem} from './form.js'
import {list, only, row, title} from './parts.js'
import {h, knob, led, mark, t} from './ui.js'

const key = (text, onclick) => h('div', {class: 'keys'}, h('button', {type: 'button', class: 'key', onclick}, text))
const disk = n => t('disk.name', {n})
const units = (names, light, text) => !!names?.length && list(names.map(name => row({before: only(light), title: name, text})))

const services = p => [units(p.failed, 'bad', t('unlock.unitFailed')), units(p.waiting, '', t('unlock.wait'))]

function plate({members, operation, state}) {
  return !!members?.length && h('div', {class: 'plate'}, members.map(m => {
    const step = state == 'opening' && m.state == 'closed' && operation?.member == m.number ? 'opening' : m.state
    const light = {closed: 'warn', open: 'ok', opening: 'warn wait', missing: 'bad'}[step]
    return h('div', {class: 'bay', 'data-key': String(m.number)},
      h('div', {class: 'line'}, h('span', {}, disk(m.number), m.label && ' · ' + m.label),
        h('span', {class: 'value'}, light ? t(`unlock.disk.${step}`) : t('unlock.unknown'), led(light))),
      h('div', {class: `slot ${step == 'open' ? 'opened' : ''}`}, knob()))
  }))
}

function page(panel, head, lead, light, plan, actions, detail) {
  const out = form(t('in.signout'), [], panel.signOut)
  out.querySelector('button').className = 'link'
  return h('div', {class: 'unlock'},
    h('div', {class: 'identity'}, mark(), out),
    h('div', {class: 'status'}, title(head, light, lead), plan && plate(plan), detail),
    h('div', {class: 'action'}, actions))
}

// Each group ends in a Luhn digit. Existing LUKS recovery text has no
// format: only validate a key registered as eight groups.
export function validGroup(group) {
  if (!/^[0-9]{6}$/.test(group)) return false
  const sum = [...group].reduce((n, digit, j) => {
    const value = Number(digit) * (j % 2 ? 1 : 2)
    return n + (value > 9 ? value - 9 : value)
  }, 0)
  return sum % 10 == 0
}

function wrongGroup(input) {
  const digits = input.replace(/[ -]/g, '')
  for (let i = 0; i < 8; i++) {
    if (!validGroup(digits.slice(6 * i, 6 * (i + 1)))) return i + 1
  }
  return digits.length != 48 ? 8 : 0
}

// Check the server after each attempt, including a lost response. Never
// repeat the operation from a status check or a timer.
async function follow(panel, p, choice, pending) {
  const answer = await pending
  if (!panel.active() || panel.choice !== choice) return
  if (answer.status == 401) return panel.out()
  if (answer.data.error == 'invalid_group') return {field: 'secret', text: t('unlock.group', {n: answer.data.group})}
  panel.selectionChanged = answer.status == 409
  if (!panel.selectionChanged && !answer.ok && answer.status > 0 && answer.status < 500) return problem(answer)
  panel.unconfirmed = !answer.ok && !panel.selectionChanged ? p.revision : null
  panel.checking = true
  panel.draw()
  await panel.ask(true)
  panel.checking = false
  if (panel.active()) panel.draw()
}

function resumeForm(panel, p, choice) {
  const submit = p.mounted ? t('unlock.startServices') : t('unlock.attach')
  const retry = form(submit, [], () => follow(panel, p, choice,
    call('/api/unlock', {revision: p.revision, kind: 'resume', degraded: false})),
    [link(t('unlock.check'), () => panel.ask(true))])
  retry.dataset.key = 'resume/' + p.revision
  return retry
}

function secretForm(panel, p, choice, submit) {
  const recovery = choice.view == 'recovery', groups = recovery && p.recovery == 'groups'
  const field = passwordField('secret', recovery ? t('unlock.recovery') : t('unlock.passphrase'), 'off')
  const input = field.querySelector('input')
  if (groups) input.inputMode = 'numeric'
  const navigate = view => {
    input.value = ''
    choice.view = view
    panel.draw('forward')
  }
  const mistake = text => ({field: 'secret', text})
  const badGroup = n => mistake(t('unlock.group', {n}))
  const send = async typed => {
    if (!typed.secret) return mistake(recovery ? t('unlock.needKey') : t('unlock.needPass'))
    if (new TextEncoder().encode(typed.secret).length > 1024) return mistake(t('unlock.long'))
    const bad = groups && wrongGroup(typed.secret)
    if (bad) return badGroup(bad)

    // Clear the field before waiting for anything. An uncertain result is
    // always followed by a status read, never by a second attempt.
    input.value = ''
    const pending = call('/api/unlock', {revision: p.revision, secret: typed.secret,
      kind: recovery ? 'recovery' : 'passphrase', degraded: !!choice.confirmed})
    typed.secret = ''
    return follow(panel, p, choice, pending)
  }
  const fields = form(submit, [
    h('input', {name: 'name', autocomplete: 'username', hidden: true, value: panel.person.name}),
    field, note(groups ? t('unlock.groups') : recovery ? t('unlock.existing') : t('unlock.hint')),
  ], send, [
    recovery ? [link(t('unlock.usePass'), () => navigate('')), link(t('unlock.lost'), () => navigate('lost'))]
      : p.recovery && link(t('unlock.useKey'), () => navigate('recovery')),
    choice.confirmed && link(t('unlock.keep'), () => { choice.confirmed = false; navigate('') }),
  ])
  // The frame preserves an active form during polling. A new revision or a
  // different secret needs an empty field and a fresh submit callback.
  fields.dataset.key = [p.revision, recovery, choice.confirmed].join('/')
  return fields
}

function fault(op) {
  if (!op?.problem) return
  const known = ['wrong_secret', 'stale', 'hardware', 'incompatible', 'timeout', 'mount_failed', 'service_failed', 'interrupted', 'unsafe']
  return h('p', {role: 'alert', class: 'notice'}, led('bad'),
    h('span', {}, op.member ? disk(op.member) + '. ' : '', known.includes(op.problem) ? t(`unlock.error.${op.problem}`) : t('error.other')))
}

// The first real unlock is when an alert would have helped. A visit to a
// server that was already open never asks for permission.
export function unlockOffer(panel) {
  const leave = alerts => {
    try { if (panel.hasAlerts) localStorage.setItem('unlockOffer', '1') } catch { /* Storage can be off. */ }
    panel.showResult = false
    if (alerts) panel.go('server', 'alerts')
    else panel.go('home')
  }
  let offered = false
  try { offered = !!localStorage.getItem('unlockOffer') } catch { /* Storage can be off. */ }
  if (!panel.hasAlerts || offered) return key(t('unlock.home'), () => leave(false))
  return [list(row({title: t('unlock.next'), text: t('unlock.notify')})),
    key(t('unlock.alerts'), () => leave(true)), link(t('unlock.later'), () => leave(false))]
}

export function unlockScreen(state, panel) {
  if (panel.person.role != 'owner') return page(panel, t('unlock.owner'), t('unlock.family'), '', null,
    key(t('unlock.again'), panel.refresh))
  const p = state.server?.unlock
  if (!p || p.state == 'off') {
    panel.choice = null
    panel.showResult = false
    return
  }
  const check = key(t('unlock.check'), () => panel.ask(true))
  const repair = link(t('store.repair'), () => {
    for (const input of document.querySelectorAll('.unlock input[name=secret]')) input.value = ''
    panel.choice = null
    panel.go('server', 'storage')
  })
  const last = t('unlock.last', {time: at(state.server.unlockTime ?? state.server.now)})
  if (state.mode != 'good' || state.unreachable) {
    if (!panel.choice && !panel.showResult) return
    return page(panel, state.why.title, last, '', p, [note(t('unlock.continues')), check])
  }
  if (p.state == 'unknown' || !p.members?.length || !p.revision) return page(panel, t('unlock.unknown'), t('unlock.checkFailed'), 'warn', null, [check, repair])
  const opened = p.state == 'open' && p.mounted && !p.readOnly
  if (opened && p.failed?.length) return page(panel, t('unlock.stalled'), t('unlock.mounted'), 'warn', p, [services(p), check])
  if (opened && !p.waiting?.length) {
    if (panel.choice) panel.showResult = true
    panel.choice = null
    if (panel.showResult) return page(panel, t('unlock.ready'), t('unlock.mounted'), 'ok', p, unlockOffer(panel))
    return
  }
  panel.showResult = false
  if (panel.choice?.revision != p.revision || !panel.choice) panel.choice = {revision: p.revision}
  const choice = panel.choice
  const waiting = p.waiting?.length ? note(t('unlock.waiting', {names: all(p.waiting), n: p.waiting.length})) : null
  const op = p.operation
  const alert = panel.selectionChanged ? fault({problem: 'stale'})
    : panel.unconfirmed == p.revision ? fault({problem: 'timeout'}) : fault(op)
  if (p.state == 'resume' && !panel.checking) {
    const lead = p.mounted ? t('unlock.needServices') : t('unlock.needMount')
    return page(panel, t('unlock.resume'), lead, 'warn', p, [alert, services(p), resumeForm(panel, p, choice)])
  }
  if (panel.checking || p.state == 'opening' || p.state == 'mounting' || p.state == 'mount' || p.waiting?.length && p.state == 'open') {
    const mounts = p.state != 'opening'
    const steps = mounts ? [row({before: only(p.mounted ? 'ok' : ''), title: t('unlock.fs'), text: p.mounted ? t('unlock.disk.open') : t('unlock.mountWait')})]
      : p.members.map(m => row({before: only(m.state == 'open' ? 'ok' : ''), title: disk(m.number),
        text: m.state == 'open' ? t('unlock.disk.open') : op?.member == m.number ? t('unlock.openingNow') : t('unlock.wait')}))
    return page(panel, panel.checking ? t('unlock.checking') : mounts ? t('unlock.mount') : t('unlock.opening'),
      last, '', p, [alert, list(steps), services(p), check])
  }
  if (p.mounted && p.readOnly) return page(panel, t('unlock.partial'), t('unlock.readonly'), 'warn', p,
    [note(t('unlock.copy')), key(t('unlock.again'), () => panel.ask(true)), repair])
  const missing = (p.members ?? []).filter(m => m.state == 'missing')
  if (missing.length && !choice.confirmed) {
    const head = t('unlock.missing', {n: missing.length, names: all(missing.map(m => disk(m.number)))})
    return page(panel, head, p.degraded ? t('unlock.lastMirror') : t('unlock.unsafe'), 'bad', p,
      [note(t('unlock.cables')), key(t('unlock.again'), () => panel.ask(true)),
        p.degraded && link(t('unlock.degraded'), () => { choice.confirmed = true; panel.draw('forward') }), repair],
      note(t('unlock.labels', {labels: all(missing.map(m => m.label))})))
  }
  if (choice.view == 'lost') return page(panel, t('unlock.both'), t('unlock.noKey'), '', p,
    [note(t('unlock.paper')), key(t('unlock.back'), () => { choice.view = 'recovery'; panel.draw('backward') })])
  const first = p.members.filter(m => m.state != 'missing')
  const name = first.length == 1 ? disk(first[0].number) : t('unlock.remaining')
  const submit = choice.confirmed ? t('unlock.read', {name}) : op?.problem ? t('key.again') : t('unlock.open')
  const actions = [alert, choice.confirmed && note(t('unlock.risk')), secretForm(panel, p, choice, submit)]
  if (choice.view == 'recovery') return page(panel, t('unlock.keyTitle'), p.recovery == 'groups' ? t('unlock.find') : t('unlock.existing'),
    '', p, actions, waiting)
  if (choice.confirmed) return page(panel, t('unlock.only', {name}), t('unlock.checkCopy'), 'warn', p, actions)
  const when = moment(p.boot?.start)
  const cause = p.boot?.cause == 'scheduled' ? t('unlock.scheduled') : t('unlock.unknownCause')
  const reason = when ? t('unlock.boot', {time: at(when), cause}) : cause
  return page(panel, p.state == 'partial' ? t('unlock.part') : t('storage.locked.title'), reason, 'warn', p, [actions, p.state == 'closed' && repair], waiting)
}
