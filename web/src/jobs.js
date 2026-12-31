// Jobs: the timers of the owner and the files that their scripts write.
import {about, blind, box, detail, headline} from './findings.js'
import {ago, at, each, long, moment, size, whole} from './format.js'
import {command, list, log, none, row} from './parts.js'
import {h, t} from './ui.js'

const faultOf = (server, job) => about(server, 'job', job.id)[0]

// result gives the light and the words for the last run.
function result(server, job) {
  const fault = faultOf(server, job)
  if (job.result == 'running') return ['ok wait', t('job.running')]
  if (fault) return [fault.light, t(`${fault.key}.short`)]
  if (job.timer == 'off') return ['', t('job.off')]
  return [job.result == 'ok' ? 'ok' : '', t(`job.${job.result}`)]
}

const files = n => t('job.files', {n: whole(n)})

function line(server, job) {
  const fault = faultOf(server, job), end = moment(job.end), start = moment(job.start), next = moment(job.next)
  if (job.result == 'running') return start && t('job.since', {time: ago(server.now - start)})
  if (fault) return detail(fault, server.now)
  if (job.result == 'ok' && end) return [at(end), job.files > 0 && files(job.files)].filter(Boolean).join(', ')
  return next && t('job.next', {time: at(next)})
}

// Those with a fault come first, then those that run, then the newest.
const order = server => (a, b) => !!faultOf(server, b) - !!faultOf(server, a) || (b.result == 'running') - (a.result == 'running') || moment(b.end) - moment(a.end)

export const jobRows = (server, open, most) => [...server.facts.jobs.values].sort(order(server)).slice(0, most).map(job => {
  const [light, words] = result(server, job)
  return row({key: job.id, before: job.name.toLowerCase().includes('cloud') ? 'cloud' : 'clock', title: job.name, text: line(server, job), value: words, light, open: () => open(job)})
})

// allWorked is true only if the panel knows it of each job.
export const allWorked = server => server.facts.jobs.values?.length > 0 && !blind(server, 'jobs') &&
  server.facts.jobs.values.every(j => !faultOf(server, j) && (j.result == 'ok' || j.timer == 'off'))

export function jobDetails(server, id) {
  if (blind(server, 'jobs')) return [[h('h2', {}, id)], none(t('unseen.text', {what: t('what.jobs')}))]
  const job = server.facts.jobs.values?.find(j => j.id == id)
  if (!job) return [[h('h2', {}, id)], none(t('tray.gone'))]
  const faults = about(server, 'job', id), start = moment(job.start), end = moment(job.end), next = moment(job.next), [light, words] = result(server, job)
  return [
    [h('h2', {}, job.name), h('p', {class: 'lead'}, job.every > 0 ? t('job.each', {time: each(job.every)}) : t('job.timer'))],
    faults.map(f => box(f, server.now)),
    faults.some(f => f.key == 'job.stopped') && [h('p', {class: 'gap'}, t('command.start')), command(`sudo systemctl start ${job.unit}`)],
    list(
      row({key: 'last', before: 'health', title: t('job.last'), text: end > 0 && ago(server.now - end), value: words, light, strong: true}),
      start > 0 && end >= start && row({key: 'took', before: 'clock', title: t('job.took'), value: long(end - start), strong: true}),
      next > 0 && row({key: 'next', before: 'next', title: t('job.next.title'), value: at(next), strong: true}),
      job.files > 0 && row({key: 'files', before: 'files', title: t('job.copied'), text: job.bytes > 0 && size(job.bytes), value: whole(job.files), strong: true}),
      row({key: 'unit', before: 'log', title: t('job.unit'), text: job.unit || job.id})),
    job.unit && log('job', id),
  ]
}

export function jobsScreen(server, open) {
  if (blind(server, 'jobs')) return none(t('unseen.text', {what: t('what.jobs')}))
  if (server.facts.jobs.problem == 'reading') return none(t('disk.reading'))
  return server.facts.jobs.values?.length ? list(jobRows(server, j => open('server', 'jobs', j.id))) : none(t('jobs.none'))
}

// serviceDetails shows how to see why a part of Debian has a fault.
export function serviceDetails(server, name) {
  const fault = server.findings.find(f => f.key == 'service.failed' && f.values.service == name)
  if (!fault) return [[h('h2', {}, name)], none(blind(server, 'services') ? t('unseen.text', {what: t('what.services')}) : t('service.fine'))]
  return [[h('h2', {}, headline(fault)), h('p', {class: 'lead'}, detail(fault, server.now))], h('p', {class: 'gap'}, t('command.why')), command(`systemctl status ${name}`)]
}
