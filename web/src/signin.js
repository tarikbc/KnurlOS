// Sign-in, the way back after a forgotten password, and the first screen after
// both. Before the sign-in nothing here tells something about the server.
import {call} from './api.js'
import {back, codeField, field, form, link, note, passwordField, problem} from './form.js'
import {buzz, h, led, mark, opens, rattles, show, t, wait} from './ui.js'

// enter turns the screw, then goes in.
async function enter(panel, screw, state) {
  buzz(8)
  opens(screw)
  await wait(520)
  panel.enter(state)
}

export function signInScreen(panel, way, notice) {
  const top = mark()
  const send = async ({name, password}) => {
    if (!name) return {field: 'name', text: t('setup.you.noname')}
    if (!password) return {field: 'password', text: t('signin.nopassword')}
    const answer = await call('/api/signin', {name, password})
    if (answer.ok) return enter(panel, top, answer.data)
    rattles(top)
    return problem(answer)
  }
  const body = form(t('signin.key'), [
    field('name', t('signin.name'), {autocomplete: 'username', maxLength: 200}),
    passwordField('password', t('signin.password'), 'current-password'),
  ], send, [link(t('signin.forgot'), () => panel.open('forgot'))])
  const extra = notice && h('p', {class: 'notice', role: 'status'}, led('warn'), h('span', {}, notice))
  show({top, title: t('signin.title'), extra, body}, way)
}

export function forgotScreen(panel, way) {
  const top = mark()
  const send = async ({code, password}) => {
    if (!code) return {field: 'code', text: t('setup.code.missing')}
    if ([...password].length < 8) return {field: 'password', text: t('setup.you.short')}
    const answer = await call('/api/reset', {code, password})
    if (answer.ok) return enter(panel, top, answer.data)
    if (answer.data.error == 'no_owner') return panel.refresh()
    rattles(top)
    return problem(answer)
  }
  const body = form(t('forgot.key'), [
    codeField(t('forgot.code')),
    passwordField('password', t('forgot.password'), 'new-password'),
  ], send, [note(t('forgot.note')), back(() => panel.back())])
  const extra = h('p', {class: 'command'}, h('code', {}, t('forgot.command')))
  show({top, title: t('forgot.title'), lead: t('forgot.how'), extra, body}, way)
}

export function helloScreen(panel, way, person) {
  const out = async () => {
    const answer = await call('/api/signout', {})
    if (answer.ok) panel.enter({person: null}, 'back')
    else panel.fail(answer)
  }
  const body = h('div', {class: 'form keys'}, h('button', {class: 'key second', onclick: out}, t('in.signout')))
  show({top: mark(), title: t('in.title', {name: person.name}), lead: t('in.lead'), light: 'ok', body}, way)
}

// lostScreen stands in place of a screen that we cannot prove any more.
export function lostScreen(panel, {title, lead}, again) {
  const top = mark()
  show({top, title, lead, light: 'bad', body: form(t('key.again'), [], () => panel.refresh())})
  if (again) rattles(top)
}
