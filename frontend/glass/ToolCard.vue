<template>
  <aside ref="card" class="glass toolCard" :hidden="!open" :aria-label="title">
    <div class="cardTitle">
      <b>{{ title }}</b>
      <button class="cardClose" type="button" :aria-label="closeLabel" @click="emit('close')">
        <svg aria-hidden="true"><use href="#close" /></svg>
      </button>
    </div>
    <slot />
  </aside>
</template>

<script setup lang="ts">
import { useTemplateRef, watch } from 'vue'

const props = defineProps<{ title: string; closeLabel: string; open: boolean }>()
const emit = defineEmits<{ close: [] }>()
const card = useTemplateRef<HTMLElement>('card')

watch(
  () => props.open,
  (open) => {
    if (!open || !card.value) return
    card.value.scrollTop = 0
    card.value
      .querySelector<HTMLElement>('input:enabled, button:enabled:not(.cardClose)')
      ?.focus({ preventScroll: true })
  },
  { flush: 'post' }
)
</script>

<style scoped>
.cardTitle {
  display: flex;
  align-items: center;
  justify-content: space-between;
}
button {
  display: grid;
  place-items: center;
  width: var(--tap);
  height: var(--tap);
  margin-right: -12px;
  border: 0;
  padding: 0;
  border-radius: 50%;
  background: transparent;
  color: var(--sub);
  cursor: pointer;
}
svg {
  width: 20px;
  height: 20px;
  stroke: currentColor;
  stroke-width: 1.7;
  stroke-linecap: round;
}
button:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: 3px;
}
@media (hover: hover) {
  button:hover {
    background: var(--lift);
  }
}
@media (prefers-reduced-motion: no-preference) {
  button {
    transition:
      transform 0.17s ease,
      background 0.16s;
  }
  button:active {
    transform: scale(0.96);
  }
}
</style>
