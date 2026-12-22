import { useEffect, useRef, useState, type FC } from "react"
import { useTheme } from "next-themes"

import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"

import "rapidoc"
import type { RapiDocElement } from "rapidoc"

import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card.tsx"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select.tsx"

// Requests carry this deployment's session, so always send them back to it.
// default-api-server alone only picks from the spec's own list, and falls back
// to production when this origin is not on it.
const apiServer = `${window.location.origin}/api/v1`

type RdThemeMode = "auto" | "light" | "dark"

export const DocsPage: FC = () => {
  const { theme, systemTheme, setTheme } = useTheme()

  // Read before the first render: <rapi-doc> 15 does not send an API key that
  // is set between its creation and the spec loading.
  const [orgId, setOrgId] = useState(() => localStorage.getItem("autoglue.org") ?? "")
  const [rdThemeMode, setRdThemeMode] = useState<RdThemeMode>("auto")

  // It also drops a key that changes while the spec is loading, so hand it the
  // current one again once it is ready to take it.
  const docsRef = useRef<RapiDocElement>(null)
  useEffect(() => {
    const el = docsRef.current
    if (!el) return
    const resend = () => {
      const key = el.getAttribute("api-key-value")
      el.setAttribute("api-key-value", key ?? "")
      if (key === null) el.removeAttribute("api-key-value")
    }
    el.addEventListener("spec-loaded", resend)
    return () => el.removeEventListener("spec-loaded", resend)
  }, [])

  const appTheme = theme === "system" ? systemTheme : theme
  const autoTheme = appTheme === "dark" ? "dark" : "light"
  const colorScheme = rdThemeMode === "auto" ? autoTheme : rdThemeMode

  const handleSaveOrg = () => {
    localStorage.setItem("autoglue.org", orgId.trim())
  }

  const handleResetOrg = () => {
    localStorage.removeItem("autoglue.org")
    setOrgId("")
  }

  return (
    <div className="flex h-[100svh] flex-col">
      {/* Control bar */}
      <Card className="rounded-none border-b">
        <CardHeader className="py-3">
          <CardTitle className="flex flex-wrap items-center justify-between gap-4 text-base">
            <span>AutoGlue API Docs</span>
            <div className="flex items-center gap-2 text-xs">
              <div className="flex flex-wrap items-center gap-3 text-xs">
                {/* Theme selector */}
                <div className="flex items-center gap-2">
                  <span className="text-muted-foreground">Docs theme</span>
                  <Select
                    value={rdThemeMode}
                    onValueChange={(v) => {
                      const mode = v as RdThemeMode
                      setRdThemeMode(mode)

                      if (mode === "auto") {
                        setTheme("system")
                      } else {
                        setTheme(v)
                      }
                    }}
                  >
                    <SelectTrigger className="h-8 w-[120px]">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="auto">Auto (match app)</SelectItem>
                      <SelectItem value="light">Light</SelectItem>
                      <SelectItem value="dark">Dark</SelectItem>
                    </SelectContent>
                  </Select>
                </div>

                {/* Org ID controls */}
                <div className="flex items-center gap-2">
                  <span className="text-muted-foreground">Org ID (X-ORG-ID)</span>
                  <Input
                    className="h-8 w-80"
                    value={orgId}
                    onChange={(e) => setOrgId(e.target.value)}
                    placeholder="org_..."
                  />
                  <Button size="sm" onClick={handleSaveOrg}>
                    Save
                  </Button>
                  <Button size="sm" variant="outline" onClick={handleResetOrg}>
                    Reset
                  </Button>
                </div>
              </div>
            </div>
          </CardTitle>
        </CardHeader>
        <CardContent className="text-muted-foreground py-0 pb-2 text-xs">
          Requests from <code>&lt;rapi-doc&gt;</code> will include:
          <code className="ml-1">Cookie: ag_jwt=…</code> and{" "}
          <code className="ml-1">X-ORG-ID={orgId}</code>
          {!orgId && <> (set an Org ID above to send an X-ORG-ID header)</>}
        </CardContent>
      </Card>

      <rapi-doc
        ref={docsRef}
        id="autoglue-docs"
        spec-url="/swagger/openapi.json"
        server-url={apiServer}
        default-api-server={apiServer}
        color-scheme={colorScheme}
        api-key-name="X-ORG-ID"
        api-key-location="header"
        api-key-value={orgId.trim() || undefined}
        render-style="read"
        show-header="false"
        persist-auth="true"
        allow-advanced-search="true"
        schema-description-expanded="true"
        allow-schema-description-expand-toggle="false"
        allow-spec-file-download="true"
        allow-spec-file-load="false"
        allow-spec-url-load="false"
        allow-try="true"
        schema-style="tree"
        fetch-credentials="include"
      />
    </div>
  )
}
