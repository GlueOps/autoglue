import { DocsPage } from "@/pages/docs-page"
import { fireEvent, render, screen } from "@testing-library/react"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

vi.mock("rapidoc", () => ({}))
vi.mock("next-themes", () => ({
  useTheme: () => ({ theme: "light", systemTheme: "light", setTheme: vi.fn() }),
}))

/**
 * Stands in for how rapidoc 15 treats its API key: it reads the attribute when
 * it starts loading the spec, and ignores changes until the spec has loaded.
 */
class FakeRapiDoc extends HTMLElement {
  static observedAttributes = ["api-key-value"]
  loaded = false
  sentKey: string | null = null

  connectedCallback() {
    this.sentKey = this.getAttribute("api-key-value")
  }
  attributeChangedCallback(_name: string, _old: string | null, value: string | null) {
    if (this.loaded) this.sentKey = value
  }
  finishLoading() {
    this.loaded = true
    this.dispatchEvent(new CustomEvent("spec-loaded"))
  }
}
customElements.define("rapi-doc", FakeRapiDoc)

const docs = () => document.querySelector<FakeRapiDoc>("rapi-doc")!
const orgInput = () => screen.getByPlaceholderText("org_...")

describe("DocsPage", () => {
  beforeEach(() => {
    const store = new Map<string, string>()
    vi.stubGlobal("localStorage", {
      getItem: (k: string) => store.get(k) ?? null,
      setItem: (k: string, v: string) => store.set(k, v),
      removeItem: (k: string) => store.delete(k),
    })
  })
  afterEach(() => vi.unstubAllGlobals())

  it("sends the stored org from the first render", () => {
    localStorage.setItem("autoglue.org", "org-1")
    render(<DocsPage />)
    expect(docs().sentKey).toBe("org-1")
  })

  it("sends an org that changed while the spec was loading", () => {
    localStorage.setItem("autoglue.org", "org-1")
    render(<DocsPage />)
    fireEvent.change(orgInput(), { target: { value: "org-2" } })
    docs().finishLoading()
    expect(docs().sentKey).toBe("org-2")
  })

  it("sends no org when it was reset while the spec was loading", () => {
    localStorage.setItem("autoglue.org", "org-1")
    render(<DocsPage />)
    fireEvent.click(screen.getByRole("button", { name: "Reset" }))
    docs().finishLoading()
    expect(docs().sentKey).toBeNull()
  })
})
