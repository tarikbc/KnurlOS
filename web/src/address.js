// The safe address: the name and the token of the owner, the work of the gate,
// and a test from this browser. The owner can leave the page at any time.
import {call} from './api.js'
import {box, detail, faults, why} from './findings.js'
import {field, form, link, note, passwordField, problem} from './form.js'
import {at, moment, on} from './format.js'
import {icon, list, none, row} from './parts.js'
import {h, led, steps as travel, t} from './ui.js'

const steps = ['token', 'name', 'seen', 'proof', 'done']
const fixes = {token_wrong: 'token', token_weak: 'token', zone_missing: 'token', name_taken: 'take', limit: ''} // all others: again

// The link fills in the two rights that the token needs.
const rights = [{key: 'dns', type: 'edit'}, {key: 'zone', type: 'read'}]
const cloudflare = 'https://dash.cloudflare.com/profile/api-tokens'
const newToken = `${cloudflare}?permissionGroupKeys=${encodeURIComponent(JSON.stringify(rights))}&accountId=*&zoneId=all&name=KnurlOS`

// working says that the gate does something now, so the page asks often.
export const working = a => a?.domain && !a.problem && a.step != 'done'

// addressLine is the address in the list of the server.
export function addressLine(a) {
  if (!a) return {}
  if (!a.domain) return {text: t('address.none')}
  const [value, light] = a.step == 'done' ? ['address.good', 'ok'] : a.problem ? ['address.stopped', 'warn'] : ['address.works', 'ok wait']
  return {text: a.domain, value: t(value), light}
}

const network = a => ({...a, network: a.network || t('address.network')})
const lead = (light, text) => h('p', {class: 'lead'}, light && led(light), h('span', {}, text))
const away = (to, text) => h('a', {class: 'link', href: to, target: '_blank', rel: 'noopener'}, icon('open'), text)

/* ---------- The pages that the owner opens ---------- */

// turn opens one of the pages below, or the address as it is now.
function turn(panel, next, way = 'forward') {
  panel.turn = next && {...next, way}
  panel.draw()
  scrollTo(0, 0)
}

// addressBack is the way back inside of the address, or nothing at its first page.
export function addressBack(a, panel) {
  const {turn: now} = panel
  if (now?.page == 'token' && now.named) return () => turn(panel, {...now, page: 'name'}, 'backward')
  if (now?.page == 'left' || now && a?.domain) return () => turn(panel, null, 'backward')
}

function choice(name, options) {
  return h('div', {class: 'choices', role: 'radiogroup', 'aria-label': t(`address.${name}`)}, options.map(([value, text, checked]) =>
    h('label', {class: 'choice'}, h('input', {type: 'radio', name, value, checked}), h('span', {class: 'tick', 'aria-hidden': 'true'}),
      h('span', {class: 'words'}, t(`address.${name}.${value}`), h('small', {}, text)))))
}

// fullName reads the name also out of a whole address, as somebody copies it.
function fullName(typed) {
  try {
    const name = new URL(/^\w+:\/\//.test(typed) ? typed : `https://${typed}`).hostname.replace(/\.$/, '')
    return /^([a-z\d-]+\.)+[a-z][a-z\d-]+$/.test(name) && name
  } catch { /* it has a space, for example */ }
}

function namePage(a, panel) {
  const was = panel.turn ?? a, home = !a.private || was.reach == 'home'
  return [travel(1, 3), lead('', t('address.lead')), h('p', {class: 'small gap'}, t('address.need')),
    form(t('key.next'), [
      field('domain', t('address.domain'), {inputMode: 'url', autocomplete: 'off', value: was.domain ?? ''}), note(t('address.domain.text')), note(t('address.care')),
      a.private ? [h('p', {class: 'name ask'}, t('address.reach')), choice('reach', [['private', t('address.reach.private.text', network(a)), !home], ['home', t('address.reach.home.text'), home]])] : note(t('address.reach.only'))],
    async typed => {
      const domain = fullName(typed.domain)
      if (!domain) return {field: 'domain', text: t('address.domain.wrong')}
      turn(panel, {page: 'token', domain, reach: typed.reach ?? 'home', named: true})
    })]
}

// A form that asks for the password once more. The hidden name tells a password
// manager whose it is. It stands before all other fields.
const owner = ({person}) => h('input', {name: 'name', autocomplete: 'username', value: person.name, hidden: true})
const password = () => passwordField('password', t('setup.you.password'), 'current-password')

// wrong gives the problem of such a form.
const wrong = answer => answer.data.error == 'signin_wrong' ? {field: 'password', text: t('error.password_wrong')} : problem(answer)

const tokenPage = (a, panel) => [travel(2, 3), lead('', t('address.token.lead')),
  h('div', {class: 'keys short'}, h('a', {class: 'key second', href: newToken, target: '_blank', rel: 'noopener'}, icon('open'), t('address.token.open'))),
  h('ol', {class: 'how'}, [1, 2, 3, 4].map(n => h('li', {}, t(`address.token.${n}`, panel.turn)))),
  form(t('address.start'), [owner(panel), passwordField('token', t('address.token'), 'off'), note(t('address.token.note')),
    password(), note(t('address.password.note'))],
  async ({token, password}) => {
    const {domain, reach} = panel.turn, answer = await call('/api/address', {domain, reach, token, password})
    if (!answer.ok) return wrong(answer)
    // The page comes new: then it may ask the new address, and the token is gone.
    location.reload()
    return new Promise(() => {})
  }, [h('p', {class: 'small gap'}, t('address.terms')), away('https://letsencrypt.org/repository/', t('address.terms.link'))])]

function stopPage(a, panel) {
  const key = form(t('address.stop'), [owner(panel), password()], async ({password}) => {
    const answer = await call('/api/address/stop', {password}), {left} = answer.data
    if (!answer.ok) return wrong(answer)
    await panel.ask(true)
    turn(panel, left.length ? {page: 'left', left} : null)
  })
  return [lead('warn', t('address.stop.text')), key]
}

const leftPage = (a, panel) => [lead('warn', t('address.left')), list(panel.turn.left.map(name => row({before: 'shield', title: name}))),
  away('https://dash.cloudflare.com', t('address.token.open'))]

const pages = {name: namePage, token: tokenPage, stop: stopPage, left: leftPage}

/* ---------- The address as it is now ---------- */

// progress has a light for each step that the gate reports as done.
function progress(a) {
  const now = steps.indexOf(a.step), lights = {done: 'ok', now: 'warn wait', fault: 'bad', later: ''}
  return h('ol', {class: 'list doing', 'aria-live': 'polite'}, steps.map((step, i) => {
    const state = i < now ? 'done' : i > now ? 'later' : a.problem ? 'fault' : 'now'
    return h('li', {}, h('div', {class: `row ${state}`}, h('span', {class: 'only'}, led(lights[state])),
      h('span', {class: 'words'}, t(`address.step.${step}`), state == 'fault' && h('small', {}, why(a)))))
  }))
}

// fix is the key for the one thing that helps. Without one it gives nothing.
function fix(a, panel) {
  const what = fixes[a.problem] ?? 'again'
  if (!what) return
  const fields = what == 'take' ? [h('p', {class: 'small'}, t('address.replace')),
    list((a.conflicts ?? []).map(title => row({title}))), owner(panel), password()] : []
  const key = form(t(`address.fix.${what}`), fields, async typed => {
    if (what == 'token') return turn(panel, {page: 'token', domain: a.domain, reach: a.reach})
    const answer = await call('/api/address/again', what == 'take' ? {take: a.revision, password: typed.password} : {})
    if (!answer.ok) return wrong(answer)
    await panel.ask(true)
  })
  return h('div', {class: 'short', 'data-key': what + (a.revision ?? '')}, key)
}

const stops = panel => link(t('address.stop'), () => turn(panel, {page: 'stop'}))

const makes = (a, panel) => [travel(3, 3),
  lead('', a.problem ? t(a.next ? 'address.waits' : 'address.stop.lead') : t('address.doing', a)), progress(a),
  a.problem ? [a.next && a.problem != 'limit' && h('p', {class: 'small gap'}, t('address.next', {next: at(moment(a.next))})), fix(a, panel),
    link(t('address.change'), () => turn(panel, {page: 'name', domain: a.domain, reach: a.reach})), stops(panel)]
    : h('p', {class: 'small gap'}, t('address.leave'))]

/* ---------- The test from this browser ---------- */

const port = location.port && `:${location.port}`

async function finds(name, here) {
  try {
    const r = await fetch(`https://${name}${port}/api/address/here`, {cache: 'no-store', credentials: 'omit', signal: AbortSignal.timeout(6000)})
    return (await r.json()).here == here
  } catch {
    return false
  }
}

// test says if this browser gets to the new address: "here" if it is there,
// "good", "away" if only the address for home works, "hidden" if none works, or
// "now" while it looks.
function test({domain, reach}, panel) {
  if ([domain, `home.${domain}`].includes(location.hostname)) return 'here'
  if (panel.tested?.domain == domain && panel.tested.reach == reach) return panel.tested.says
  const mine = panel.tested = {domain, reach, says: 'now'}
  // Only a page that came for this owner and this address may ask it.
  if (panel.allowed != domain) location.reload()
  else call('/api/address').then(async ({ok, data}) => {
    const [main, home] = ok ? await Promise.all([finds(domain, data.here), finds(`home.${domain}`, data.here)]) : []
    mine.says = main ? 'good' : home ? (reach == 'private' ? 'away' : 'local') : 'hidden'
    if (!ok) panel.tested = null // the next answer of the server tries again
    panel.draw()
  })
  return 'now'
}

const testAgain = () => h('div', {class: 'keys short'}, h('button', {type: 'button', class: 'key', onclick: () => location.reload()}, t('key.test')))

const homeLink = a => h('a', {class: 'key second', href: `https://home.${a.domain}${port}/`}, icon('open'), t('address.localLink'))
const results = {
  local: a => [lead('warn', t('address.localOnly')), h('div', {class: 'keys short'}, homeLink(a)), testAgain()],
  here: () => [],
  now: () => lead('warn wait', t('address.testing')),
  good: a => [lead('ok', t('address.ready', a)), h('div', {class: 'keys short'}, h('a', {class: 'key', href: `https://${a.domain}${port}/`}, icon('open'), t('address.move'))),
    h('p', {class: 'small gap'}, t('address.move.text'))],
  away: a => [lead('warn', t('address.away', network(a))), h('p', {class: 'small gap'}, t('address.away.text', network(a))), h('div', {class: 'keys short'}, homeLink(a)), testAgain()],
  hidden: a => [lead('warn', t('address.hidden.lead')),
    h('ol', {class: 'how'}, [a.reach == 'private' && 'network', 1, 2, 3].filter(Boolean).map(n => h('li', {}, t(`address.hidden.${n}`, network(a))))), testAgain()],
}

function works(a, panel, server) {
  const bad = faults(server, 'address'), says = bad.length ? 'here' : test(a, panel), good = !bad.length && ['here', 'good'].includes(says)
  // The title says what one fault is, so here is only the rest of it.
  const more = bad.length == 1 ? h('p', {class: 'small gap'}, detail(bad[0], server.now)) : bad.map(f => box(f, server.now))
  return [h('div', {'data-key': says}, more, results[says](a)), list(
    row({before: 'shield', title: a.domain, text: t(`address.reach.${a.reach}`), strong: true, ...(good && {value: t('address.good'), light: 'ok'})}),
    a.reach == 'private' && row({before: 'home', title: `home.${a.domain}`, text: t('address.home.row', network(a))}),
    !moment(a.until) ? row({before: 'clock', title: t('address.noCert'), text: a.problem && why(a)}) :
    row({before: 'clock', title: t('address.until'), text: a.problem ? t('address.ends.text', {why: why(a)}) : t('address.until.text'), value: on(moment(a.until)), strong: true})),
  a.lost == 'name_taken' ? fix({...a, problem: a.lost}, panel) : a.problem && fix(a, panel), stops(panel)]
}

export function addressScreen(server, panel) {
  const a = server.address, page = panel.turn?.page
  if (!a && page != 'token') return none(t('address.unseen'))
  const [key, inside] = pages[page] ? [page, pages[page](a, panel)] : !a.domain ? ['name', namePage(a, panel)]
    : a.step == 'done' ? ['works', works(a, panel, server)] : ['makes', makes(a, panel)]
  return h('div', {class: panel.turn?.way ?? '', 'data-key': key}, inside)
}
