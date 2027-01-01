// The account, the phone and the passkeys of this server.
import {call} from './api.js'
import {form, link, passwordField, problem} from './form.js'
import {on} from './format.js'
import {list, row, section} from './parts.js'
import {h, t} from './ui.js'

const platform = /iPhone|iPad|iPod/.test(navigator.userAgent) || navigator.platform == 'MacIntel' && navigator.maxTouchPoints > 1 ? 'iphone'
  : /Android/.test(navigator.userAgent) ? 'android' : ''
const canUse = () => window.PublicKeyCredential && window.AuthenticatorAttestationResponse?.prototype.getPublicKey
const ready = (a, now) => a?.step == 'done' && Date.parse(a.until) > now && a.domain
const here = (a, now) => ready(a, now) && [a.domain, 'home.' + a.domain].includes(location.hostname)

// These hints are not proof. The server always checks the signature.
function keep(name, value) {
  try {
    if (value == null) localStorage.removeItem(name)
    else localStorage.setItem(name, value)
  } catch { /* Storage can be off. The password still works. */ }
}
function kept(name) {
  try { return localStorage.getItem(name) } catch { return null }
}

export const thisDevice = () => kept('device')
export const forgetValues = () => keep('last', null)

export function lastValues() {
  try {
    const saved = JSON.parse(kept('last'))
    if (saved && Date.now() >= saved.time) return {age: Date.now() - saved.time, server: saved.server}
  } catch { /* There is no usable copy. */ }
}

// Only keep the data for the grey disk plate. No sessions, logs, app names,
// serial numbers or keys. Never give this snapshot to the live screens.
export function remember(server) {
  if (!here(server.address, server.now)) return forgetValues()
  const {disks, storages, health} = server.facts
  const values = disks.values ?? [], index = id => values.findIndex(d => d.id == id)
  const facts = {
    disks: {values: values.map(({name, kind, size, outside, locked}, id) => ({id: String(id), name, kind, size, outside, locked}))},
    storages: {values: (storages.values ?? []).map(({disks, name, system, used, free, fixed, problem}) =>
      ({disks: disks?.map(id => String(index(id))), name, system, used, free, fixed, problem}))},
    health: {problem: health.problem, values: values.map(d => health.values?.[d.id])},
  }
  const findings = server.findings.filter(f => f.key == 'unseen').map(f => ({key: f.key, values: {what: f.values.what.split(',').map(w => w.split(':')[0]).join(',')}}))
  for (const f of server.findings) {
    if (f.key == 'disk.gone') {
      const about = 'disk:missing-' + findings.length
      findings.push({key: f.key, about, light: f.light, values: {disk: f.values.disk, size: f.values.size}})
    } else if (f.about?.startsWith('disk:')) {
      const id = index(f.about.slice(5))
      if (id >= 0) findings.push({key: f.key, about: 'disk:' + id, light: f.light})
    }
  }
  keep('last', JSON.stringify({time: Date.now(), server: {facts, findings}}))
}

async function devices(panel) {
  const answer = await call('/api/devices')
  if (answer.ok) panel.devices = answer.data
  else if (answer.status == 401) return panel.out()
  else panel.noDevices = true
  panel.draw()
}

export function phone(panel, address, now) {
  if (panel.domain === (address?.domain ?? '') && panel.ready === !!ready(address, now)) return
  panel.domain = address?.domain ?? ''
  panel.ready = !!ready(address, now)
  panel.safe = here(address, now)
  panel.canAdd = panel.safe && canUse()
  panel.offer = panel.canAdd && !kept('offered') && !thisDevice()
  if (panel.safe && navigator.serviceWorker) navigator.serviceWorker.register('/worker.js').catch(() => {
    panel.noWorker = true
    panel.draw()
  })
  if (panel.domain || panel.devices) devices(panel)
}

function dismiss(panel) {
  panel.offer = false
  panel.draw()
}

export function offer(panel) {
  if (!panel.offer) return
  keep('offered', '1')
  return h('div', {class: 'note offer', 'data-key': 'offer'}, h('span', {}, h('b', {}, t('offer.title')), h('span', {}, t('offer.text')),
    h('span', {class: 'pair'}, link(t('offer.yes'), () => { dismiss(panel); panel.go('server', 'you', 'add') }),
      h('button', {type: 'button', class: 'link quiet', onclick: () => dismiss(panel)}, t('offer.no')))))
}

// The browser works with bytes. The API uses base64 for all byte strings.
const bytes = text => Uint8Array.from(atob(text), c => c.charCodeAt(0))
const encode = data => btoa(String.fromCharCode(...new Uint8Array(data)))
const common = c => ({id: encode(c.rawId), auth: encode(c.response.getAuthenticatorData?.() ?? c.response.authenticatorData), client: encode(c.response.clientDataJSON)})
const wrong = () => ({text: t('face.fault')})

async function add(panel, password) {
  const start = await call('/api/passkey/add', {password})
  if (!start.ok) return start.data.error == 'signin_wrong' ? {field: 'password', text: t('error.password_wrong')} : problem(start)
  const {domain, user, challenge, exclude} = start.data
  try {
    const c = await navigator.credentials.create({publicKey: {
      rp: {id: domain, name: 'KnurlOS'}, user: {id: bytes(user), name: panel.person.name, displayName: panel.person.name},
      challenge: bytes(challenge), pubKeyCredParams: [-7, -8, -257].map(alg => ({type: 'public-key', alg})),
      excludeCredentials: (exclude ?? []).map(id => ({type: 'public-key', id: bytes(id)})),
      authenticatorSelection: {residentKey: 'required', requireResidentKey: true, userVerification: 'required'},
      timeout: 110000, attestation: 'none',
    }})
    const name = platform == 'iphone' ? t('device.iphone') : platform ? t('device.android') : t('device.computer')
    const answer = await call('/api/passkey/register', {...common(c), challenge, public: encode(c.response.getPublicKey()), name})
    if (!answer.ok) return wrong()
    keep('device', encode(c.rawId))
    keep('offered', '1')
    panel.offer = false
    await devices(panel)
    panel.close()
  } catch { return wrong() }
}

export async function available() {
  if (!canUse() || !location.hostname.includes('.') || /^[\d.]+$/.test(location.hostname)) return false
  return (await call('/api/passkey')).data.available
}

export async function assertion({challenge, domain}) {
  const c = await navigator.credentials.get({publicKey: {challenge: bytes(challenge), rpId: domain, userVerification: 'required', timeout: 110000}})
  return {...common(c), challenge, signature: encode(c.response.signature), user: encode(c.response.userHandle)}
}

export async function signIn(enter) {
  const start = await call('/api/passkey/start', {})
  if (!start.ok) return problem(start)
  try {
    const proof = await assertion(start.data)
    const answer = await call('/api/passkey/signin', proof)
    if (!answer.ok) return answer.status == 403 ? wrong() : problem(answer)
    keep('device', proof.id)
    await enter(answer.data)
  } catch { return wrong() }
}

export function account(panel) {
  const keys = panel.devices ?? []
  return [
    (panel.canAdd || keys.length > 0) && section(t('you.in'), list(
      keys.map(k => row({key: k.id, before: k.name == t('device.computer') ? 'mac' : 'phone', title: k.name,
        text: k.id == thisDevice() ? t('key.here') : k.used ? t('key.used', {day: on(Date.parse(k.used))}) : t('key.unused'),
        open: () => panel.go('server', 'you', k.id)})),
      panel.canAdd && !keys.some(k => k.id == thisDevice()) && row({before: 'plus', title: t('key.add'), text: t('key.add.row'), open: () => panel.go('server', 'you', 'add')}))),
    panel.noDevices && h('p', {class: 'small'}, t('key.unread')),
    section(t('you.phone'), list(row({before: 'phone', title: t('phone.title'), text: t('phone.row'), open: () => panel.go('server', 'you', 'phone')}))),
  ]
}

function instructions(panel) {
  const head = h('h2', {}, t('phone.title'))
  if (!panel.ready) return [[head, h('p', {class: 'lead'}, t('phone.first'))],
    h('div', {class: 'keys'}, h('button', {type: 'button', class: 'key', onclick: () => panel.go('server', 'address')}, t('phone.first.key')))]
  const ways = platform ? [platform] : ['iphone', 'android']
  const to = panel.domain + (location.port ? ':' + location.port : '')
  return [[head, !platform && h('p', {class: 'lead'}, t('phone.lead'))],
    !platform && h('div', {class: 'scan'}, h('img', {class: 'qr', alt: t('phone.qr'), src: '/api/phone'}), h('p', {class: 'small'}, to)),
    !panel.safe && h('a', {class: 'link', href: 'https://' + to + '/'}, t('address.move')),
    list(ways.map(w => row({before: 'phone', title: t(`phone.${w}`), text: t(`phone.${w}.text`)}))),
    h('p', {class: 'small gap'}, panel.noWorker ? t('phone.error') : t('phone.after'))]
}

export function deviceTray(panel, id) {
  if (id == 'phone') return instructions(panel)
  if (id == 'add' && panel.canAdd) return [[h('h2', {}, t('key.add')), h('p', {class: 'lead'}, t('key.add.text'))],
    form(t('key.add.key'), [h('input', {name: 'name', autocomplete: 'username', value: panel.person.name, hidden: true}),
      passwordField('password', t('signin.password'), 'current-password')], ({password}) => add(panel, password))]
  const k = panel.devices?.find(k => k.id == id)
  if (!k) return [h('h2', {}, t('server.you')), h('p', {class: 'lead'}, panel.devices ? t('key.unread') : t('page.loading'))]
  return [[h('h2', {}, k.name), h('p', {class: 'lead'}, t('key.made', {day: on(Date.parse(k.created))}))],
    h('p', {class: 'small gap'}, t('key.remove.text')),
    form(t('key.remove'), [], async () => {
      const answer = await call('/api/devices/remove', {id})
      if (!answer.ok) return problem(answer)
      if (id == thisDevice()) keep('device', null)
      panel.close()
      await devices(panel)
    })]
}
