// folio's only script, loaded on private pages. Registers the ui-sdk elements the templates use
// and wires copy-to-clipboard to a toast. Every action still works as a plain form without it.
import "./vendor/ui-sdk/web/alert-dialog.js"
import "./vendor/ui-sdk/web/menu.js"
import "./vendor/ui-sdk/web/switch.js"
import "./vendor/ui-sdk/web/tabs.js"
import { toast } from "./vendor/ui-sdk/web/toast.js"

document.documentElement.classList.add("js")

async function copy(text) {
  try {
    await navigator.clipboard.writeText(text)
    toast("Link copied")
  } catch {
    toast("Could not copy", { description: text })
  }
}

// Buttons and menu items with data-copy="<url>".
document.addEventListener("click", (event) => {
  const el = event.target.closest("[data-copy]")
  if (!el) return
  event.preventDefault()
  copy(el.dataset.copy)
})
for (const item of document.querySelectorAll("ui-menu-item[data-copy]")) {
  item.addEventListener("select", () => copy(item.dataset.copy))
}

// Menu items with data-submit="<form id>" submit a hidden form (publish, unpublish, delete).
for (const item of document.querySelectorAll("ui-menu-item[data-submit]")) {
  item.addEventListener("select", () => document.getElementById(item.dataset.submit)?.requestSubmit())
}

// A switch inside a form submits it when toggled.
for (const sw of document.querySelectorAll("form ui-switch[data-autosubmit]")) {
  sw.addEventListener("checkedchange", () => queueMicrotask(() => sw.closest("form").requestSubmit()))
}

// Alert dialogs guarding a form submit it when confirmed.
for (const dialog of document.querySelectorAll("ui-alert-dialog[data-confirm-form]")) {
  dialog.addEventListener("openchange", (event) => {
    if (!event.detail.value && event.detail.returnValue === "confirm") {
      document.getElementById(dialog.dataset.confirmForm)?.requestSubmit()
    }
  })
}
