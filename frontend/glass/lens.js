export function mountLens(body, wall, panel, mask, mix, signal) {
  const $ = (id) => body.querySelector('#' + id),
    reduced = matchMedia('(prefers-reduced-motion: reduce)')
  let queue = () => {},
    upload = () => {},
    clear = () => {}
  const canvas = $('lens')
  const vertex = `#version 300 es
void main(){
  vec2 p=vec2(gl_VertexID==1?3.:-1.,gl_VertexID==2?3.:-1.);
  gl_Position=vec4(p,0.,1.);
}`
  const fragment = `#version 300 es
precision highp float;
uniform sampler2D wallpaper;
uniform vec2 size,bufferSize,contact,hover;
uniform vec4 source,backdrop;
uniform vec2 maskOpacity;
uniform float radius,blurPx,level,bright,age,pressure,hovering;
out vec4 frag;
float square(float n){return n*n;}
float sd(vec2 p){
 vec2 q=abs(p)-size*.5+radius;
 return length(max(q,0.))+min(max(q.x,q.y),0.)-radius;
}
vec3 scene(vec2 p,float lod){
 vec4 texel=textureLod(wallpaper,(p-source.xy)/source.zw,lod);
 vec3 raw=texel.rgb;
 if(texel.a<1.){
   // Premultiplied pixels over --wallpaper-base (ellipse at 50% 35%, farthest corner).
   vec2 uv=(p-backdrop.xy)/backdrop.zw;
   float r=length((uv-vec2(.5,.35))/vec2(.5,.65))/sqrt(2.);
   raw+=vec3((1.-texel.a)*mix(162.,119.,min(1.,r))/255.);
 }
 // The DOM mask sits behind the WebGL canvas. Apply the same tint to its samples.
 return mix(mix(raw,vec3(9.,9.,11.)/255.,maskOpacity.x),mix(raw,vec3(1.),maskOpacity.y),bright);
}
void main(){
 vec2 px=(gl_FragCoord.xy/bufferSize*vec2(1,-1)+vec2(0,1))*size;
 vec2 p=px-.5*size;
 float dist=sd(p),aa=max(.01,fwidth(dist));
 if(dist>aa){frag=vec4(0.);return;}
 vec2 normal=normalize(vec2(sd(p+vec2(.5,0))-sd(p-vec2(.5,0)),sd(p+vec2(0,.5))-sd(p-vec2(0,.5)))+.000001);
 float depth=max(0.,-dist);
 float lip=1.-smoothstep(0.,16.,depth);
 float nearLight=hovering*exp(-square(distance(px,hover)/86.));
 float tilt=.947*lip-.075*exp(-square((depth-15.)/5.));
 vec3 N=vec3(tilt*normal,sqrt(1.-tilt*tilt));
 vec3 ray=refract(vec3(0,0,-1),N,1./1.46);
 vec2 delta=px-contact;
 float hold=exp(-dot(delta,delta)/1500.)*pressure;
 float reach=length(max(contact,size-contact));
 float t=clamp(age/.78,0.,1.);
 float band=(length(delta)-(1.-pow(1.-t,1.7))*(reach+25.))/18.;
 float crest=exp(-square(band))*(1.-t),wake=exp(-square((band+1.1)/1.6))*(1.-t);
 vec2 dir=delta/max(.01,length(delta));
 vec2 loc=px+ray.xy/max(.15,-ray.z)*(26.+nearLight*8.-hold*9.)-delta*.17*hold+dir*(crest*9.-wake*5.);
 float spread=blurPx*(1.-.85*lip);
 float lod=max(0.,log2(float(textureSize(wallpaper,0).x)/source.z*max(1.,spread*1.12)));
 vec3 c=scene(loc,lod)*.24;
 for(int i=0;i<8;i++){
   float a=.785398*float(i);
   c+=scene(loc+vec2(cos(a),sin(a))*spread,lod)*.095;
 }
 if(crest>.005){
  c.r=mix(c.r,scene(loc+dir*3.*crest,lod).r,crest);
  c.b=mix(c.b,scene(loc-dir*3.*crest,lod).b,crest);
 }
 float lum=dot(c,vec3(.2126,.7152,.0722));
 float shade=level+(1.-level)*(.015+.25*smoothstep(.34,.60,lum));
 vec3 dark=mix(c,vec3(.074,.052,.066),shade);
 vec3 light=mix(c,vec3(1.,.978,.954),level+(1.-level)*(.16+.28*(1.-smoothstep(.18,.73,lum))));
 vec3 glass=mix(dark,light,bright);
 float glint=pow(abs(dot(normal,normalize(vec2(-.59,-1.)))),3.);
 vec3 reflection=scene(px+normal*42.,1.);
 glass=mix(glass,reflection,.44*lip*lip);
 glass+=vec3(1.,.978,.955)*((.28+.46*glint+nearLight*.4)*exp(-depth/1.07)+.10*lip*lip+.08*nearLight*lip+.105*crest+.065*hold);
 glass+=vec3(.06,.053,.05)*max(0.,.70-px.y/size.y);
 frag=vec4(glass,1.-smoothstep(-aa,aa,dist));
}`
  function init() {
    const gl = canvas.getContext('webgl2', {
      alpha: true,
      premultipliedAlpha: false,
      antialias: false
    })
    if (!gl) return
    let program, u
    function initResources() {
      program = gl.createProgram()
      for (const [type, src] of [
        [gl.VERTEX_SHADER, vertex],
        [gl.FRAGMENT_SHADER, fragment]
      ]) {
        const s = gl.createShader(type)
        gl.shaderSource(s, src)
        gl.compileShader(s)
        if (!gl.getShaderParameter(s, gl.COMPILE_STATUS)) throw Error(gl.getShaderInfoLog(s))
        gl.attachShader(program, s)
        gl.deleteShader(s)
      }
      gl.linkProgram(program)
      if (!gl.getProgramParameter(program, gl.LINK_STATUS))
        throw Error(gl.getProgramInfoLog(program))
      gl.useProgram(program)
      const loc = (name) => gl.getUniformLocation(program, name)
      const keys =
        'size bufferSize source backdrop maskOpacity radius blurPx level bright hover hovering contact pressure age'.split(
          ' '
        )
      u = Object.fromEntries(keys.map((n) => [n, loc(n)]))
      gl.pixelStorei(gl.UNPACK_PREMULTIPLY_ALPHA_WEBGL, true)
      gl.bindTexture(gl.TEXTURE_2D, gl.createTexture())
      gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.LINEAR_MIPMAP_LINEAR)
      gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, gl.LINEAR)
      for (let axis of [gl.TEXTURE_WRAP_S, gl.TEXTURE_WRAP_T])
        gl.texParameteri(gl.TEXTURE_2D, axis, gl.CLAMP_TO_EDGE)
    }
    initResources()
    let frame = 0,
      loaded = false,
      revealed = false,
      hover = [0, 0],
      over = 0,
      touch = [0, 0],
      force = 0,
      goal = 0,
      release = -2000,
      last = 0
    function draw(now) {
      frame = 0
      if (!loaded || gl.isContextLost()) return
      const box = panel.getBoundingClientRect(),
        bg = wall.getBoundingClientRect(),
        area = wall.parentElement.getBoundingClientRect(),
        dpr = Math.min(2, devicePixelRatio)
      const w = Math.round(box.width * dpr),
        h = Math.round(box.height * dpr)
      if (!w || !h || !bg.width || !bg.height) return
      if (canvas.width !== w || canvas.height !== h) {
        canvas.width = w
        canvas.height = h
      }
      gl.viewport(0, 0, w, h)
      gl.uniform2f(u.size, box.width, box.height)
      gl.uniform2f(u.bufferSize, w, h)
      gl.uniform4f(u.source, bg.x - box.x, bg.y - box.y, bg.width, bg.height)
      gl.uniform4f(u.backdrop, area.x - box.x, area.y - box.y, area.width, area.height)
      gl.uniform1f(u.radius, parseFloat(getComputedStyle(panel).borderRadius))
      gl.uniform1f(u.level, 1 - Number($('alpha').value) / 100)
      gl.uniform1f(u.blurPx, Number($('blur').value))
      gl.uniform1f(u.bright, mix())
      gl.uniform2f(u.maskOpacity, mask.dark, mask.light)
      gl.uniform2f(u.hover, ...hover)
      gl.uniform1f(u.hovering, over)
      force += (goal - force) * (1 - Math.exp(-Math.min(36, now - last) * 0.028))
      last = now
      gl.uniform2f(u.contact, ...touch)
      gl.uniform1f(u.pressure, reduced.matches ? 0 : force)
      gl.uniform1f(u.age, reduced.matches ? 1 : (now - release) / 1000)
      gl.drawArrays(gl.TRIANGLES, 0, 3)
      panel.classList.add('ready')
      if (Math.abs(goal - force) > 0.002 || now - release < 800) queue()
    }
    function fallback() {
      loaded = false
      cancelAnimationFrame(frame)
      frame = 0
      panel.classList.remove('ready')
    }
    clear = () => {
      revealed = false
      fallback()
    }
    signal.addEventListener(
      'abort',
      () => {
        clear()
        gl.deleteProgram(program)
        gl.getExtension('WEBGL_lose_context')?.loseContext()
      },
      { once: true }
    )
    queue = () => {
      if (loaded && !signal.aborted && !frame) frame = requestAnimationFrame(draw)
    }
    upload = () => {
      revealed = true
      if (signal.aborted || gl.isContextLost()) return
      try {
        const width = wall.naturalWidth,
          height = wall.naturalHeight
        if (!width || !height || !wall.crossOrigin) return fallback()
        const limit = Math.min(8192, gl.getParameter(gl.MAX_TEXTURE_SIZE))
        // Keep the original for CSS and cropping. Bound only the GPU copy and its mipmaps.
        const scale = Math.min(1, limit / Math.max(width, height), 4096 / Math.sqrt(width * height))
        let source = wall
        if (scale < 1) {
          source = document.createElement('canvas')
          source.width = Math.max(1, Math.floor(width * scale))
          source.height = Math.max(1, Math.floor(height * scale))
          const ctx = source.getContext('2d')
          if (!ctx) return fallback()
          ctx.drawImage(wall, 0, 0, source.width, source.height)
        }
        gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA, gl.RGBA, gl.UNSIGNED_BYTE, source)
        gl.generateMipmap(gl.TEXTURE_2D)
        if (gl.getError() !== gl.NO_ERROR) return fallback()
        loaded = true
        queue()
      } catch (err) {
        fallback()
        console.warn(err)
      }
    }
    panel.onpointermove = (e) => {
      if (e.pointerType === 'mouse' && !reduced.matches) {
        const r = panel.getBoundingClientRect()
        over = 1
        hover = [e.clientX - r.left, e.clientY - r.top]
        queue()
      }
    }
    panel.onpointerleave = () => {
      over = 0
      queue()
    }
    panel.addEventListener('feedback', (e) => {
      const { x, y, phase } = e.detail
      if (phase === 'hold') {
        touch = [x, y]
        goal = 1
        release = -2000
      } else {
        goal = 0
        release = phase === 'release' && !reduced.matches ? performance.now() : -2000
      }
      queue()
    })
    canvas.addEventListener(
      'webglcontextlost',
      (e) => {
        e.preventDefault()
        fallback()
      },
      { signal }
    )
    canvas.addEventListener(
      'webglcontextrestored',
      () => {
        try {
          initResources()
          if (revealed) upload()
        } catch (err) {
          fallback()
          console.warn(err)
        }
      },
      { signal }
    )
  }
  try {
    init()
  } catch (err) {
    console.warn(err)
  }

  const observer = new ResizeObserver(() => queue())
  observer.observe(panel)
  signal.addEventListener('abort', () => observer.disconnect(), { once: true })
  window.addEventListener('scroll', () => queue(), { passive: true, signal })
  body.addEventListener('input', () => queue())
  body.addEventListener('click', () => queue())
  function feedback(button, phase, x, y) {
    button.classList.toggle('active', phase === 'hold')
    const r = panel.getBoundingClientRect()
    panel.dispatchEvent(
      new CustomEvent('feedback', { detail: { phase, x: x - r.left, y: y - r.top } })
    )
  }
  for (const button of body.querySelectorAll('.action')) {
    let held = false,
      cancelled = false
    function down(x, y) {
      const r = button.getBoundingClientRect()
      held = true
      cancelled = false
      button.style.setProperty('--cx', x - r.x + 'px')
      button.style.setProperty('--cy', y - r.y + 'px')
      feedback(button, 'hold', x, y)
    }
    function end(cancel = false) {
      if (!held) return
      held = false
      cancelled = cancel
      feedback(button, cancel ? 'cancel' : 'release', 0, 0)
    }
    button.onpointerdown = (e) => {
      if (e.button !== 0 || !e.isPrimary) return
      button.setPointerCapture(e.pointerId)
      down(e.clientX, e.clientY)
    }
    button.onpointerup = (e) => {
      const b = button.getBoundingClientRect()
      end(e.clientX < b.x || e.clientX > b.right || e.clientY < b.y || e.clientY > b.bottom)
    }
    button.onpointercancel = button.onlostpointercapture = button.onblur = () => end(true)
    button.addEventListener(
      'click',
      (e) => {
        if (cancelled && e.detail) {
          e.preventDefault()
          e.stopImmediatePropagation()
        }
        cancelled = false
      },
      true
    )
    button.onkeydown = (e) => {
      if (['Enter', ' '].includes(e.key)) {
        if (e.repeat) {
          e.preventDefault()
          return
        }
        const r = button.getBoundingClientRect()
        down(r.x + r.width / 2, r.y + r.height / 2)
      }
    }
    button.onkeyup = (e) => {
      if (['Enter', ' '].includes(e.key)) end()
    }
  }

  return { queue: () => queue(), upload: () => upload(), clear: () => clear() }
}
