// Fields, errors and waits. All forms of the panel work the same way.
import {arrow, buzz, h, led, t} from './ui.js'

let last = 0 // for the id of each field

// field is a line to type in. props go to the input.
export function field(name, label, props) {
  const id = `f${++last}`
  // The blank placeholder tells the styles if the field is empty.
  const input = h('input', {id, name, placeholder: ' ', autocapitalize: 'off', spellcheck: false, ...props})
  // Not in the props: some browsers have a property with this name that takes only true or false.
  input.setAttribute('autocorrect', 'off')
  return h('div', {class: 'field'}, h('label', {for: id}, label), h('div', {class: 'slot'}, input))
}

export const codeField = (label, value = '') =>
  field('code', label, {value, class: 'code', autocomplete: 'one-time-code', autocapitalize: 'characters', maxLength: 16})

// passwordField has a key that shows what you typed.
export function passwordField(name, label, autocomplete) {
  const e = field(name, label, {type: 'password', autocomplete})
  const input = e.querySelector('input'), key = h('button', {type: 'button'}, t('key.show'))
  const see = yes => {
    input.type = yes ? 'text' : 'password'
    key.textContent = yes ? t('key.hide') : t('key.show')
  }
  key.onclick = () => {
    see(input.type == 'password')
    input.focus()
  }
  input.hide = () => see(false)
  e.querySelector('.slot').append(key)
  return e
}

export const note = text => h('p', {class: 'small'}, text)

export const link = (text, onclick) => h('button', {type: 'button', class: 'link', onclick}, text)

export const back = onclick => h('button', {type: 'button', class: 'link back', onclick}, arrow(), t('key.back'))

const problems = {
  helper_down: {text: t('error.helper_down')},
  gate_down: {text: t('error.gate_down')},
  domain_wrong: {field: 'domain', text: t('address.domain.wrong')},
  token_form: {field: 'token', text: t('address.token.wrong')},
  no_network: {text: t('address.reach.gone')},
  signin_wrong: {field: 'password', text: t('signin.wrong')},
  code_dead: {field: 'code', text: t('setup.code.dead')},
  username_space: {field: 'name', text: t('setup.you.space')},
  name_missing: {field: 'name', text: t('setup.you.noname')},
  name_long: {field: 'name', text: t('error.name_long')},
  password_short: {field: 'password', text: t('setup.you.short')},
  password_long: {field: 'password', text: t('error.password_long')},
}

// lost tells why there is no answer from the panel, or nothing if there is one.
export function lost({status, data}) {
  if (status == 0) return {title: t('offline.title'), lead: t('offline.lead')}
  if (status >= 502 && !['helper_down', 'gate_down'].includes(data.error)) return {title: t('gate.down.title'), lead: t('gate.down.lead')}
}

// problem gives the words for an answer that is not good, and the field to go to.
export function problem(answer) {
  const {status, data} = answer, gone = lost(answer)
  if (gone) return {text: `${gone.title}. ${gone.lead}`}
  if (status == 429) return {wait: data.seconds}
  if (data.error == 'code_wrong') return {field: 'code', text: t('setup.code.wrong', {left: data.left})}
  return problems[data.error] ?? {text: t('error.other')}
}

const time = seconds => seconds < 60 ? t('time.seconds', {n: seconds}) : t('time.minutes', {n: Math.ceil(seconds / 60)})

// form shows the parts, one line for a problem, and the key. send gets the typed
// values and gives a problem back, or nothing when all is well. While it works,
// a second tap does nothing.
export function form(key, parts, send, below = []) {
  const line = h('p', {class: 'problem', id: `f${++last}`, role: 'alert'})
  const button = h('button', {class: 'key'}, key)
  const e = h('form', {class: 'form', noValidate: true}, parts, line, h('div', {class: 'keys'}, button), below)
  let busy = false
  e.take = () => {} // a new answer of the server does not take away what a person types

  const rest = yes => {
    busy = yes
    // Not "disabled", because then the key would lose the focus.
    button.setAttribute('aria-disabled', yes)
  }
  const clear = () => {
    line.replaceChildren()
    for (const input of e.querySelectorAll('input')) {
      input.removeAttribute('aria-invalid')
      input.removeAttribute('aria-describedby')
    }
  }
  const say = (light, text) => line.replaceChildren(led(light), h('span', {}, text))

  // hold counts down. The key rests until the server takes the next try.
  const hold = seconds => {
    const end = performance.now() + seconds * 1000
    rest(true)
    const step = () => {
      const left = Math.ceil((end - performance.now()) / 1000)
      if (!e.isConnected) return
      if (left < 1) {
        clear()
        line.removeAttribute('aria-live')
        return rest(false)
      }
      say('warn', t('signin.wait', {time: time(left)}))
      line.setAttribute('aria-live', 'off') // a screen reader reads the first line only
      setTimeout(step, 250)
    }
    step()
  }

  // fail shows a problem.
  e.fail = ({field, text, wait}) => {
    clear()
    if (wait) return hold(wait)
    say('bad', text)
    const input = field && e.elements[field]
    if (!input) return
    input.setAttribute('aria-invalid', 'true')
    input.setAttribute('aria-describedby', line.id)
    input.focus()
    input.select()
  }

  e.onsubmit = async event => {
    event.preventDefault()
    if (busy) return
    clear()
    const typed = {}
    for (const input of e.querySelectorAll('input')) {
      if (input.type == 'radio' && !input.checked) continue
      typed[input.name] = input.type == 'password' || input.hide ? input.value : input.value.trim()
      input.hide?.() // so that the browser knows it as a password when it offers to keep it
    }
    rest(true)
    const bad = await send(typed)
    rest(false)
    if (bad && e.isConnected) {
      buzz([20, 40, 20])
      e.fail(bad)
    }
  }
  return e
}
