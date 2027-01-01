// What the panel says about a fault, and the one thing to do next. The words
// are in words/en.json, the values come from the server.
import {ago, all, at, each, memory, moment, on, size} from './format.js'
import {h, led, t} from './ui.js'

const what = list => all(list.split(',').map(w => {
  const [kind, ...name] = w.split(':')
  return t(`what.${kind}`, {name: name.join(':')})
}))

const forms = {
  free: v => size(+v), size: v => memory(+v), percent: v => Math.floor(v * 100),
  time: (v, now) => ago(now - moment(v)), date: v => on(moment(v)), every: v => each(+v), what,
  next: v => at(moment(v)),
}

// why gives the words for a problem of the safe address.
export const why = a => t(`address.${a.problem}`, {...a, next: at(moment(a.next))})

function say(f, part, now) {
  const values = Object.fromEntries(Object.entries(f.values).map(([k, v]) => [k, forms[k] ? forms[k](v, now) : v]))
  if (values.why) values.why = why({...f.values, problem: values.why})
  return t(`${f.key}.${part}`, values)
}

export const headline = f => say(f, 'title')

// detail is the second line. The value "form" names another text for it.
export const detail = (f, now) => say(f, f.values.form ?? 'text', now)

export const box = (f, now) => h('div', {class: 'note', 'data-key': f.key}, led(f.light), h('span', {}, h('b', {}, headline(f)), h('span', {}, detail(f, now))))

export const about = (server, kind, id) => server.findings.filter(f => f.about == `${kind}:${id}`)

/* ---------- What the panel cannot see ---------- */

const unseen = server => server.findings.filter(f => f.key == 'unseen').flatMap(f => f.values.what.split(',')).map(w => w.split(':')[0])

// blind says that the values of a group are old or missing, so nobody may see them as true.
export const blind = (server, group) => unseen(server).includes(group)

const parts = {disks: {about: ['disk', 'storage'], what: ['disks', 'health', 'healths', 'storage']}, jobs: {about: ['job'], what: ['jobs', 'job']}, address: {about: [], what: ['address']}}

// faults gives the findings for one part of the server.
export const faults = (server, part) => server.findings.filter(f => parts[part]?.about.includes(f.about.split(':')[0]) ||
  f.key.startsWith({disks: 'storage.', address: 'address.'}[part]) || f.key == 'unseen' && parts[part]?.what.some(w => unseen(server).includes(w)))

/* ---------- The next step ---------- */

// place is where the person sees more about it.
function place({key, about, values}) {
  const [kind, ...rest] = about.split(':'), id = rest.join(':')
  if (kind == 'app') return ['apps', id]
  if (kind == 'job') return ['server', 'jobs', id]
  if (kind == 'disk') return ['server', 'disks', id]
  if (kind == 'storage' || key.startsWith('storage.')) return ['server', 'disks']
  if (key.startsWith('address.')) return ['server', 'address']
  if (key == 'service.failed') return ['home', 'service', values.service]
  if (key == 'apps.off' || key == 'memory.full') return ['apps']
}

// next gives the key of a finding, or nothing. Its words say what comes.
export function next(f, open) {
  const to = place(f)
  return to && {words: t(`${f.key}.do`), go: () => open(...to)}
}
