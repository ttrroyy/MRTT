// The winter palette's snow, the same as in the app (WinterSnow.kt): over the page, out of the way of clicks and screen
// readers, about 30 frames a second. A hidden tab stops it, and with reduced motion the flakes stand still.
let canvas = null;
let seconds = 0;
let last = 0;
let request = 0;

const part = (index, step) => (index + 1) * step % 1;

function draw() {
  const width = innerWidth;
  const height = innerHeight;
  const scale = devicePixelRatio || 1;
  const pixels = [Math.round(width * scale), Math.round(height * scale)];
  if (canvas.width !== pixels[0] || canvas.height !== pixels[1]) [canvas.width, canvas.height] = pixels;
  const context = canvas.getContext('2d');
  context.setTransform(scale, 0, 0, scale, 0, 0);
  context.clearRect(0, 0, width, height);
  const count = Math.min(60, Math.max(16, Math.floor(width * height / 7000)));
  for (let index = 0; index < count; index++) {
    const near = part(index, .7548776662);
    const y = (part(index, .5698402910) * (height + 12) + seconds * (9 + near * 20)) % (height + 12) - 6;
    const sway = Math.sin(seconds * (.25 + part(index, .4142135624) * .4) + index) * (6 + near * 10);
    context.fillStyle = `rgb(225 232 255 / ${(70 + near * 110) / 255})`;
    context.beginPath();
    context.arc(part(index, .6180339887) * width + sway, y, .8 + near * 1.1, 0, 2 * Math.PI);
    context.fill();
  }
}

function frame(now) {
  const passed = now - last;
  if (passed >= 30) {
    last = now;
    if (!matchMedia('(prefers-reduced-motion: reduce)').matches) seconds += Math.min(passed, 100) / 1000;
    draw();
  }
  request = requestAnimationFrame(frame); // a hidden tab gets no frames
}

export function letItSnow(on) {
  if (on === !!canvas) return;
  if (!on) {
    cancelAnimationFrame(request);
    canvas.remove();
    canvas = null;
    return;
  }
  canvas = document.createElement('canvas');
  canvas.className = 'snow';
  canvas.setAttribute('aria-hidden', 'true');
  document.documentElement.append(canvas);
  draw();
  request = requestAnimationFrame(frame);
}
