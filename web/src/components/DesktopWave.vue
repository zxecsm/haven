<template>
  <svg
    class="bottom-wave"
    xmlns="http://www.w3.org/2000/svg"
    viewBox="0 24 150 28"
    preserveAspectRatio="none"
    aria-hidden="true"
  >
    <defs>
      <path
        id="haven-bottom-wave-item"
        d="M-160 44c30 0 58-18 88-18s58 18 88 18 58-18 88-18 58 18 88 18v44h-352z"
      />
    </defs>
    <g class="bottom-wave-main">
      <use href="#haven-bottom-wave-item" x="50" y="0" />
      <use href="#haven-bottom-wave-item" x="50" y="3" />
      <use href="#haven-bottom-wave-item" x="50" y="6" />
    </g>
  </svg>
</template>

<style scoped>
.bottom-wave {
  position: fixed;
  bottom: 0;
  left: 0;
  z-index: 0;
  width: 100vw;
  height: 5.5rem;
  pointer-events: none;
}

.bottom-wave-main > use {
  fill: var(--h-primary);
  opacity: 0.1;
  animation: wave-move 12s linear infinite;
}

.bottom-wave-main > use:nth-child(1) {
  animation-delay: -2s;
}

.bottom-wave-main > use:nth-child(2) {
  animation-delay: -2s;
  animation-duration: 5s;
}

.bottom-wave-main > use:nth-child(3) {
  animation-delay: -4s;
  animation-duration: 3s;
}

@keyframes wave-move {
  from {
    transform: translate(-5.625rem, 0);
  }

  to {
    transform: translate(5.3125rem, 0);
  }
}
</style>
