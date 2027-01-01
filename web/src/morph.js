// morph makes an old part of the page the same as a new one and leaves alone what
// did not change. So a new answer of the server does not take away the focus, the
// place in a list, or a text that somebody marks.

const keyOf = node => node.dataset?.key

export function morph(old, now) {
  if (old.nodeType != now.nodeType || old.nodeName != now.nodeName || keyOf(old) != keyOf(now)) return old.replaceWith(now)
  if (old.nodeType == Node.TEXT_NODE) {
    if (old.data != now.data) old.data = now.data
    return
  }
  // Some parts have a life of their own: a gauge moves, a form has a typed text.
  if (old.take) return old.take(now)
  if (old instanceof SVGElement) {
    if (!old.isEqualNode(now)) old.replaceWith(now)
    return
  }
  for (const {name} of [...old.attributes]) if (!now.hasAttribute(name)) old.removeAttribute(name)
  for (const {name, value} of now.attributes) if (name != 'style' && old.getAttribute(name) != value) old.setAttribute(name, value)
  if (old.style.cssText != now.style.cssText) old.style.cssText = now.style.cssText
  old.onclick = now.onclick

  const known = new Map([...old.childNodes].filter(keyOf).map(e => [keyOf(e), e]))
  let at = old.firstChild
  for (const next of [...now.childNodes]) {
    const match = keyOf(next) ? known.get(keyOf(next)) : at && !keyOf(at) ? at : null
    known.delete(keyOf(next)) // two things with one key must not become one
    if (!match) {
      old.insertBefore(next, at)
      continue
    }
    if (match == at) at = at.nextSibling
    else old.insertBefore(match, at)
    morph(match, next)
  }
  while (at) {
    const next = at.nextSibling
    at.remove()
    at = next
  }
}
