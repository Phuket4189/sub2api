const svgNamespace = 'http://www.w3.org/2000/svg'
const drawingTags = new Set(
  'svg g defs path polygon polyline line rect circle ellipse text tspan linearGradient radialGradient stop clipPath animate animateTransform'.split(' ')
)
const drawingAttributes = new Set(
  ('id class viewBox preserveAspectRatio width height x y x1 x2 y1 y2 cx cy r rx ry fx fy d points ' +
   'transform opacity fill fill-opacity fill-rule stroke stroke-width stroke-opacity stroke-linejoin stroke-linecap ' +
   'stroke-dasharray stroke-dashoffset clip-path offset stop-color stop-opacity gradientUnits gradientTransform ' +
   'font-size font-family text-anchor dominant-baseline vector-effect').split(' ')
)
const motionAttributes = new Set(
  'attributeName type values from to by dur repeatCount begin keyTimes keySplines calcMode additive fill'.split(' ')
)
const animatedProperties = new Set(
  'transform opacity x y x1 x2 y1 y2 cx cy r rx ry width height fill stroke stroke-width stroke-dashoffset'.split(' ')
)

// Permit ordinary SVG values and references to gradients or clipping paths in this image.
function drawingValue(value: string): boolean {
  if (/^url\(#[\w-]+\)$/.test(value)) return true
  return /^[\w\s.,#%()+-]*$/.test(value) && !/url\s*\(/i.test(value)
}

// Keep class rules and keyframes used for SVG animation. Omit styles with imports, resource
// functions, escapes or strings. The generated SVG is only ever displayed in image mode.
function drawingCSS(css: string): string {
  const rules = css.replace(/\/\*[\s\S]*?\*\//g, '')
  if (!/^[\w\s.#%,:;{}()@*+>~-]*$/.test(rules)) return ''
  if (/@(?!keyframes\b)|(?:url|image|image-set|src|paint|attr|var)\s*\(/i.test(rules)) return ''
  return rules
}

export function intelligencePreview(reply: string): string | null {
  // Template contents are inert, including images, frames and scripts.
  const template = document.createElement('template')
  template.innerHTML = reply
  const original = template.content.querySelector('svg')
  if (!original) return null

  const image = document.implementation.createDocument(svgNamespace, 'svg')
  let count = 0
  let hasDrawing = false
  function copy(source: Element, output: Element, depth: number) {
    const motion = source.localName === 'animate' || source.localName === 'animateTransform'
    for (const { name, value } of Array.from(source.attributes)) {
      if (motion) {
        if (motionAttributes.has(name) && value.split(';').every(drawingValue)) output.setAttribute(name, value)
      } else if (name === 'style') {
        const safe = drawingCSS(value)
        if (safe) output.setAttribute(name, safe)
      } else if (drawingAttributes.has(name) && drawingValue(value)) {
        output.setAttribute(name, value)
      }
    }
    if (depth >= 48 || count >= 2500) return
    for (const node of source.childNodes) {
      if (++count > 2500) return
      if (node.nodeType === Node.TEXT_NODE && (source.localName === 'text' || source.localName === 'tspan')) {
        output.appendChild(image.createTextNode(node.textContent || ''))
        continue
      }
      if (!(node instanceof Element) || node.namespaceURI !== svgNamespace || !drawingTags.has(node.localName)) continue
      if ((node.localName === 'animate' || node.localName === 'animateTransform') &&
          !animatedProperties.has(node.getAttribute('attributeName') || '')) continue
      if (/^(path|polygon|polyline|line|rect|circle|ellipse|text)$/.test(node.localName)) hasDrawing = true
      const child = image.createElementNS(svgNamespace, node.localName)
      output.appendChild(child)
      copy(node, child, depth + 1)
    }
  }

  copy(original, image.documentElement, 0)
  if (!hasDrawing) return null
  for (const source of template.content.querySelectorAll('style')) {
    const css = drawingCSS(source.textContent || '')
    if (!css) continue
    const style = image.createElementNS(svgNamespace, 'style')
    style.textContent = css
    image.documentElement.appendChild(style)
  }
  const svg = new XMLSerializer().serializeToString(image)
  return 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(svg)
}
