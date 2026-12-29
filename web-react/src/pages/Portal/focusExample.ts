// Let React update the snippet and a closing dialog restore focus before
// moving the reader to the example. Keep the step list in view on desktop.
export function focusExample(codeOnly: boolean) {
  requestAnimationFrame(() => {
    const target = document.getElementById(codeOnly ? 'relay-example' : 'quickstart');
    target?.focus({ preventScroll: true });
    target?.scrollIntoView({ block: 'start' });
  });
}
