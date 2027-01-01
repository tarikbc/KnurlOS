// Home: is all well, how much space is left, the apps, and what ran today.
import {caps} from './apps.js'
import {copies, dataStorages, plate, space} from './disks.js'
import {blind, detail, headline, next} from './findings.js'
import {ago} from './format.js'
import {form, link} from './form.js'
import {jobRows} from './jobs.js'
import {list, none, only, row, section, title} from './parts.js'
import {h, t} from './ui.js'

// Without a fresh answer these stand in the title: nobody knows if all is well.
const instead = {wait: {key: 'looking', light: '', values: {what: 'server'}}, blind: {key: 'unseen', light: 'warn', values: {form: 'all'}}}

// head gives the title. The worst finding is the title, the others follow as a list.
function head({server, age, mode}, open) {
  const [first, ...more] = instead[mode] ? [instead[mode]] : server.findings, now = server?.now
  if (!first) return title(t('home.good'), 'ok', h('span', {class: 'when'}, t('home.checked', {time: ago(age)})))
  const step = f => f.about == null ? null : next(f, open), act = step(first)
  return [title(headline(first), first.light || null, detail(first, now)),
    act && h('button', {type: 'button', class: 'link more', onclick: act.go}, act.words),
    more.length > 0 && h('div', {class: 'findings'}, list(more.map(f =>
      row({key: `${f.key} ${f.about}`, before: only(f.light), title: headline(f), text: detail(f, now), open: step(f)?.go}))))]
}

// before is the screen until the first answer is here.
export const before = state => h('div', {class: 'home'}, h('div', {class: 'top'}, head(state)))

export function homeScreen(state, open) {
  const {server, mode} = state, {disks, apps, jobs} = server.facts
  // Something that cannot be read must not look as if it is gone.
  const unread = name => section(name, none(t('home.unread')))
  const sees = !blind(server, 'disks'), some = (group, values) => !blind(server, group) && values?.length > 0
  return h('div', {class: 'home'},
    h('div', {class: 'top'}, head(state, open)),
    !sees && h('div', {class: 'object'}, unread(t('server.disks'))),
    sees && disks.values?.length > 0 && h('section', {class: 'object'}, plate(server, d => open('home', 'disk', d.id)), captions(server, mode == 'good')),
    h('div', {class: 'side'},
      blind(server, 'apps') && unread(t('nav.apps')),
      some('apps', apps.values) && section(t('nav.apps'), caps(server, a => open('home', 'app', a.id))),
      blind(server, 'jobs') && unread(t('server.jobs')),
      some('jobs', jobs.values) && h('section', {class: 'section', 'data-key': 'jobs'},
        h('div', {class: 'pair'}, h('h2', {class: 'name'}, t('server.jobs')), jobs.values.length > 3 && link(t('home.jobs.all'), () => open('server', 'jobs'))),
        list(jobRows(server, j => open('home', 'job', j.id), 3)))))
}

const captions = (server, fresh) => {
  const data = dataStorages(server)
  return data.filter(s => s.used + s.free > 0).map(s =>
    h('p', {class: 'caption', 'data-key': s.id}, data.length > 1 && [s.name, ': '], space(s), h('small', {}, fresh && copies(server, s))))
}

// lostScreen: no answer. Nobody knows if the server has a fault, so there is no
// light. The old values stay below, grey.
export function lostScreen({server, age, why}, again) {
  const away = why.title == t('offline.title') // or only the panel does not answer
  const key = form(t('key.again'), [], async () => await again() ? null : {text: t('offline.still')})
  return h('div', {class: 'home', 'data-key': away},
    h('div', {class: 'top'}, title(why.title, away ? null : 'bad', away ? t('offline.meaning') : why.lead, server && [' ', h('span', {class: 'last'}, t('offline.last', {time: ago(age)}))])),
    h('section', {class: 'object short'}, away && list(
      row({before: 'net', title: t('offline.away'), text: t('offline.away.text')}),
      row({before: 'home', title: t('offline.home'), text: t('offline.home.text')}),
      row({before: 'power', title: t('offline.power'), text: t('offline.power.text')})),
      key, h('p', {class: 'small gap'}, t('offline.self'))),
    (server?.facts.disks.values?.length > 0 || server?.findings.some(f => f.key == 'disk.gone')) && h('div', {class: 'side stale'}, section(t('offline.before'), plate(server), captions(server))))
}
