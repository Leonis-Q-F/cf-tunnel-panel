export function Logo() {
  return (
    <svg viewBox="0 0 32 32" fill="none" aria-hidden="true">
      <rect width="32" height="32" rx="9" fill="#285BE2" />
      <g stroke="white" strokeWidth="2.2" strokeLinecap="round">
        <path d="M6.5 22v-6a9.5 9.5 0 0 1 19 0v6" opacity=".52" />
        <path d="M10.7 23v-7a5.3 5.3 0 0 1 10.6 0v7" />
        <path d="M16 16v8" />
      </g>
    </svg>
  )
}
export function Art() {
  return (
    <svg
      className="art"
      viewBox="0 0 380 124"
      preserveAspectRatio="xMaxYMid meet"
      fill="none"
      aria-hidden="true"
    >
      <defs>
        <pattern id="dots" width="10" height="10" patternUnits="userSpaceOnUse">
          <circle cx="2" cy="2" r=".9" fill="currentColor" />
        </pattern>
        <radialGradient id="fade">
          <stop offset=".4" stopColor="white" />
          <stop offset="1" stopColor="white" stopOpacity="0" />
        </radialGradient>
        <mask id="soft">
          <rect width="380" height="124" fill="url(#fade)" />
        </mask>
        <linearGradient id="beam">
          <stop stopColor="#6494fa" stopOpacity="0" />
          <stop offset=".24" stopColor="#5789ff" />
          <stop offset=".78" stopColor="#2c60f3" />
          <stop offset="1" stopColor="#70acff" stopOpacity=".05" />
        </linearGradient>
        <linearGradient id="glass" x1="0" x2="1" y1="0" y2="1">
          <stop stopColor="#95ccff" stopOpacity=".5" />
          <stop offset=".6" stopColor="#598dff" stopOpacity=".11" />
          <stop offset="1" stopColor="#295ee9" stopOpacity=".45" />
        </linearGradient>
      </defs>
      <rect width="380" height="124" fill="url(#dots)" mask="url(#soft)" />
      <path
        d="M45 82H80C123 82 121 44 166 44H276C317 44 318 20 372 20M30 103H120C152 103 154 77 190 77H285C314 77 336 107 375 107"
        stroke="currentColor"
        strokeWidth="1.3"
        strokeDasharray="3 4"
      />
      <g transform="translate(0 -2) rotate(-9 204 62)">
        <path d="M181 20H238A23 43 0 0 1 238 106H181Z" fill="var(--casing)" opacity=".66" />
        <g fill="url(#glass)" stroke="#6599fb" strokeWidth="1.1">
          <ellipse cx="241" cy="63" rx="23" ry="43" opacity=".42" />
          <ellipse cx="227" cy="63" rx="23" ry="43" opacity=".54" />
          <ellipse cx="213" cy="63" rx="23" ry="43" opacity=".65" />
          <ellipse cx="199" cy="63" rx="23" ry="43" opacity=".77" />
          <ellipse cx="185" cy="63" rx="23" ry="43" opacity=".88" />
          <ellipse cx="171" cy="63" rx="23" ry="43" stroke="#3b77f6" />
        </g>
        <ellipse
          cx="171"
          cy="63"
          rx="16"
          ry="33"
          fill="var(--surface)"
          stroke="#5686ef"
          strokeWidth="1.3"
        />
        <path
          d="M12 19H60C97 19 104 55 139 55H278C305 55 309 36 345 36H375M6 63H380M34 103H82C111 103 117 71 149 71H278C307 71 315 94 346 94H380"
          stroke="url(#beam)"
          strokeWidth="1.6"
        />
        <path d="M171 20A23 43 0 0 1 171 106" stroke="#376ff4" strokeWidth="2" />
        <g fill="#548dff" stroke="var(--surface)" strokeWidth="1.8">
          <circle cx="91" cy="63" r="4" />
          <circle cx="133" cy="54.6" r="3.6" />
          <circle cx="285" cy="63" r="4.3" />
          <circle cx="310" cy="45.6" r="3.3" />
          <circle cx="321" cy="87.3" r="3.5" />
        </g>
      </g>
    </svg>
  )
}
export function Cloudflare() {
  return (
    <svg aria-hidden="true" width="21" height="15" viewBox="0 0 32 20">
      <path
        fill="#f48120"
        d="M.7 17.9c-.8-3.7 2-6.7 5.4-6.7C5.3 7.8 8.5 5.7 11 7.3 14.8-2.7 27.2 1 26.6 10l-4.1 7.9z"
      />
      <path fill="#ffac43" d="M22.6 17.9l4.1-8c3.8.5 5.8 4.1 4.9 8z" />
      <path d="M6.5 14h16l4.2-4" stroke="var(--surface)" strokeWidth="1.2" fill="none" />
    </svg>
  )
}
