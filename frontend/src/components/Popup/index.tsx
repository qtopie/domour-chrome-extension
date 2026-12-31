import { useState, useEffect, useRef } from "react";
import { sendMessage } from "../../utils/sendMessage";
import { resolveSiteRule, hostFromUrl } from "../../types/siteRules";
import { matchPerHost } from "../../types/requestHeaders";
import type { HeaderKV } from "../../types/requestHeaders";
import { useI18n } from "../../i18n/I18nProvider";
import { resolveProfileColor } from "../../types/proxyIcon";
import BrandLogo from "../BrandLogo";

declare const chrome: any;

interface ProxyProfile {
  id: string;
  name: string;
  type: string;
  [key: string]: any;
}

interface HdrEdit {
  key: string;
  value: string;
}

export default function PopupApp() {
  const { t } = useI18n();
  const [profiles, setProfiles] = useState<ProxyProfile[]>([]);
  const [activeProfileId, setActiveProfileId] = useState<string>("direct");
  const [isConnected, setIsConnected] = useState<boolean>(false);
  const [currentHost, setCurrentHost] = useState<string>("");
  const [rule, setRule] = useState<any>(null);
  const [hdrKvs, setHdrKvs] = useState<HdrEdit[]>([]);
  const [hdrDirty, setHdrDirty] = useState<boolean>(false);
  const hdrDirtyRef = useRef(false);
  const currentHostRef = useRef<string>("");
  const windowIdRef = useRef<number | undefined>(undefined);
  const tabIdRef = useRef<number | undefined>(undefined);

  useEffect(() => {
    const hasChrome = typeof chrome !== "undefined" && chrome.storage && chrome.storage.local;
    if (!hasChrome) return;

    // Pre-fetch windowId so chrome.sidePanel.open() can be invoked synchronously
    // within the click handler's user gesture.
    chrome.windows?.getCurrent?.((win: any) => {
      if (typeof win?.id === "number") {
        windowIdRef.current = win.id;
      }
    });

    // 1. Proxy state
    sendMessage<any>({ type: "GET_PROXY_STATE" }, (res) => {
      if (res) {
        setProfiles(res.profiles || []);
        setActiveProfileId(res.activeProfileId || "direct");
      }
    });

    // 2. Bridge status
    sendMessage<{ connected?: boolean }>(
      { type: "CHECK_CONNECTION" },
      (response) => {
        if (response) setIsConnected(!!response.connected);
      }
    );

    // 3. Site rules + current tab host
    chrome.tabs?.query({ active: true, currentWindow: true }, (tabs: any[]) => {
      const tab = tabs && tabs[0];
      if (typeof tab?.id === "number") {
        tabIdRef.current = tab.id;
      }
      if (typeof tab?.windowId === "number" && windowIdRef.current === undefined) {
        windowIdRef.current = tab.windowId;
      }
      if (tab && tab.url) {
        const host = hostFromUrl(tab.url);
        currentHostRef.current = host;
        setCurrentHost(host);
        sendMessage<any>({ type: "GET_SITE_RULES" }, (res) => {
          if (res && res.rules) {
            setRule(resolveSiteRule(res.rules, host));
          }
        });
        loadHostHeaders(host);
      }
    });

    // Live updates
    const onMessage = (msg: any) => {
      const host = currentHostRef.current;
      if (msg.type === "PROXY_PROFILES_UPDATED") {
        setProfiles(msg.profiles || []);
        if (msg.activeProfileId) setActiveProfileId(msg.activeProfileId);
      } else if (msg.type === "SITE_RULES_UPDATED" && msg.rules) {
        if (host) setRule(resolveSiteRule(msg.rules, host));
      } else if (msg.type === "REQUEST_HEADERS_UPDATED" && msg.config) {
        if (host && !hdrDirtyRef.current) syncHeadersFromConfig(msg.config, host);
      }
    };
    chrome.runtime?.onMessage?.addListener(onMessage);
    return () => {
      chrome.runtime?.onMessage?.removeListener(onMessage);
    };
  }, []);

  const syncHeadersFromConfig = (config: any, host: string) => {
    const matched = matchPerHost(config, host);
    const headers: HeaderKV[] = matched ? config.perHost?.[matched]?.headers ?? [] : [];
    setHdrKvs(headers.map((h) => ({ key: h.key, value: h.value })));
    hdrDirtyRef.current = false;
    setHdrDirty(false);
  };

  const loadHostHeaders = (host: string) => {
    if (!host) return;
    sendMessage<any>({ type: "GET_REQUEST_HEADERS" }, (res) => {
      if (res && res.success && res.config) syncHeadersFromConfig(res.config, host);
    });
  };

  const updateKv = (i: number, field: "key" | "value", val: string) => {
    hdrDirtyRef.current = true;
    setHdrDirty(true);
    setHdrKvs((prev) => prev.map((kv, idx) => (idx === i ? { ...kv, [field]: val } : kv)));
  };

  const addKvRow = () => {
    hdrDirtyRef.current = true;
    setHdrDirty(true);
    setHdrKvs((prev) => [...prev, { key: "", value: "" }]);
  };

  const removeKvRow = (i: number) => {
    hdrDirtyRef.current = true;
    setHdrDirty(true);
    setHdrKvs((prev) => prev.filter((_, idx) => idx !== i));
  };

  const saveHostHeaders = () => {
    if (!currentHost) return;
    const headers = hdrKvs
      .filter((kv) => kv.key.trim() !== "")
      .map((kv) => ({ key: kv.key.trim(), value: kv.value }));
    if (headers.length === 0) {
      sendMessage<any>(
        { type: "REMOVE_HOST_HEADERS", host: currentHost },
        (res) => {
          if (res && res.success && res.config) syncHeadersFromConfig(res.config, currentHost);
        }
      );
      return;
    }
    sendMessage<any>(
      { type: "SET_HOST_HEADERS", host: currentHost, headers },
      (res) => {
        if (res && res.success && res.config) syncHeadersFromConfig(res.config, currentHost);
      }
    );
  };

  const switchProfile = (id: string) => {
    setActiveProfileId(id);
    sendMessage({ type: "SET_ACTIVE_PROXY", profileId: id });
  };

  const toggleSiteFlag = (flag: "inject" | "bypassProxy" | "cookies") => {
    if (!currentHost) return;
    const current = rule;
    const patch = { [flag]: !(current ? current[flag] : false) };
    sendMessage<any>({ type: "SET_SITE_RULE", host: currentHost, patch }, (res) => {
      if (res && res.rules && currentHost) {
        setRule(resolveSiteRule(res.rules, currentHost));
      }
    });
  };

  const openSidePanel = () => {
    if (typeof chrome === "undefined" || !chrome.sidePanel) return;
    const openWithTarget = (opts: { windowId?: number; tabId?: number }) => {
      chrome.sidePanel.open(opts, () => {
        if (chrome.runtime?.lastError) {
          console.warn(chrome.runtime.lastError);
          return;
        }
        window.close();
      });
    };

    if (typeof windowIdRef.current === "number") {
      openWithTarget({ windowId: windowIdRef.current });
      return;
    }
    if (typeof tabIdRef.current === "number") {
      openWithTarget({ tabId: tabIdRef.current });
      return;
    }
    chrome.windows?.getCurrent?.((win: any) => {
      if (typeof win?.id === "number") {
        openWithTarget({ windowId: win.id });
      }
    });
  };

  return (
    <div className="popup-container">
      <header className="popup-header">
        <BrandLogo size={22} />
        <div className="popup-status-pill" aria-live="polite">
          <span className={`status-dot ${isConnected ? "active" : "offline"}`} />
          <span className="popup-status">{isConnected ? t("common.active") : t("common.offline")}</span>
        </div>
      </header>

      <section className="popup-section">
        <h3 className="popup-section-title">{t("popup.proxyProfile")}</h3>
        {profiles.map((p) => {
          const profileColor = resolveProfileColor(p as any);
          return (
            <label key={p.id} className={`popup-profile ${activeProfileId === p.id ? "selected" : ""}`}>
              <input
                type="radio"
                name="proxy-profile"
                checked={activeProfileId === p.id}
                onChange={() => switchProfile(p.id)}
              />
              <span
                className="popup-profile-dot"
                style={{ backgroundColor: profileColor }}
              />
              <span>{p.name}</span>
            </label>
          );
        })}
      </section>

      <section className="popup-section">
        <h3 className="popup-section-title">
          {t("popup.currentSite")} <span className="popup-host">{currentHost || t("popup.unknown")}</span>
        </h3>
        {currentHost ? (
          <div className="popup-toggles">
            <label>
              <input type="checkbox" checked={!!rule?.inject} onChange={() => toggleSiteFlag("inject")} />
              {t("popup.allowInject")}
            </label>
            <label>
              <input type="checkbox" checked={!!rule?.bypassProxy} onChange={() => toggleSiteFlag("bypassProxy")} />
              {t("popup.bypassProxy")}
            </label>
            <label>
              <input type="checkbox" checked={!!rule?.cookies} onChange={() => toggleSiteFlag("cookies")} />
              {t("popup.allowCookie")}
            </label>
          </div>
        ) : (
          <p className="popup-muted">{t("popup.noActiveTab")}</p>
        )}
      </section>

      <section className="popup-section">
        <h3 className="popup-section-title">{t("popup.siteHeaders")}</h3>
        {currentHost ? (
          <div className="hdr-kv-rows popup-hdr-rows">
            {hdrKvs.length === 0 && <p className="popup-muted">{t("popup.noHeaders")}</p>}
            {hdrKvs.map((kv, i) => (
              <div key={i} className="hdr-kv-row">
                <input
                  className="hdr-kv-key"
                  placeholder="Key"
                  value={kv.key}
                  onChange={(e) => updateKv(i, "key", e.target.value)}
                />
                <span className="hdr-kv-sep">:</span>
                <input
                  className="hdr-kv-value"
                  placeholder="Value"
                  value={kv.value}
                  onChange={(e) => updateKv(i, "value", e.target.value)}
                />
                <button className="popup-kv-del" onClick={() => removeKvRow(i)} title={t("headers.deleteRowTitle")}>
                  ×
                </button>
              </div>
            ))}
            <div className="hdr-actions">
              <button type="button" className="add-kv-btn" onClick={addKvRow}>
                {t("popup.add")}
              </button>
              <button
                type="button"
                className={`popup-options-btn ${hdrDirty ? "popup-btn-primary" : ""}`}
                onClick={saveHostHeaders}
              >
                {hdrDirty ? t("popup.save") : t("popup.sync")}
              </button>
            </div>
          </div>
        ) : (
          <p className="popup-muted">{t("popup.noActiveTab")}</p>
        )}
      </section>

      <footer className="popup-footer">
        <div className="popup-footer-btns">
          <button
            type="button"
            onClick={() => openSidePanel()}
            className="popup-options-btn popup-btn-primary"
          >
            {t("popup.openPanel")}
          </button>
          <button
            type="button"
            onClick={() => chrome.runtime?.openOptionsPage?.()}
            className="popup-options-btn"
          >
            {t("common.openSettings")}
          </button>
        </div>
      </footer>
    </div>
  );
}
