// Draw the same wooded valley at each viewport size.
const canvas = document.querySelector('canvas')
const ctx = canvas.getContext('2d')

function draw() {
  const w = canvas.clientWidth, h = canvas.clientHeight
  const scale = Math.min(devicePixelRatio, 2)
  canvas.width = w * scale
  canvas.height = h * scale
  ctx.scale(scale, scale)
  let seed = 29
  const random = () => (seed = seed * 16807 % 2147483647) / 2147483647
  const rise = Math.min(340, w * .21)
  ctx.fillStyle = '#ed7741'
  ctx.beginPath()
  ctx.arc(w * .82, h - 158 - rise * .52, Math.min(65, w * .068), 0, Math.PI * 2)
  ctx.fill()

  function pine(x, y, height) {
    ctx.beginPath()
    ctx.moveTo(x, y - height)
    for (const side of [-1, 1]) {
      ctx.moveTo(x, y - height)
      for (let i = 1; i <= 12; i++) {
        const dx = height * side * i * (.009 + random() * .008)
        const dy = y - height + height * i / 12
        ctx.lineTo(x + dx, dy)
        ctx.lineTo(x + dx * .42, dy - height * .034)
      }
      ctx.lineTo(x, y)
    }
    ctx.fill()
  }

  const colors = ['#cfceb0','#aaba99','#7c9e82','#507e68','#295b4d','#103a32']
  colors.forEach((color, layer) => {
    ctx.fillStyle = color
    const ground = x => {
      const u = x / w
      const slope = Math.abs(2 * u - 1) ** 1.65
      const ridge = slope * rise * (1 - layer * .125)
      return h - 145 + layer * 26 - ridge + Math.sin(8*u + layer*2)*19
        + Math.sin(22*u + layer)*7 + Math.sin(x*.05)*2
    }
    ctx.beginPath()
    ctx.moveTo(0,h)
    for (let x=0; x<=w+2; x+=2) ctx.lineTo(x,ground(x))
    ctx.lineTo(w,h)
    ctx.fill()
    for (let x=0; x<w; x+=1+random()*layer*2) {
      const edge = Math.abs(2*x/w-1) ** 4
      const height = (4 + layer**2 * (1.7 + edge * Math.min(9,w/150))) * (.26 + random()*.74)
      pine(x,ground(x)+3,height)
    }
  })
}

new ResizeObserver(draw).observe(canvas)
