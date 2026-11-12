const { chromium } = require('/usr/lib/node_modules/@playwright/cli/node_modules/playwright');
const path = require('path');
const fs = require('fs');

async function main() {
  const extensionPath = path.resolve(__dirname, 'frontend/dist');
  const userDataDir = path.resolve(__dirname, '.edge-profile-test-plugin-ui');
  const serverBaseURL = 'http://127.0.0.1:39071';

  console.log(`[Plugin UI E2E] Extension Path: ${extensionPath}`);
  console.log(`[Plugin UI E2E] Target Gateway:  ${serverBaseURL}`);

  if (fs.existsSync(userDataDir)) {
    fs.rmSync(userDataDir, { recursive: true, force: true });
  }

  const browserContext = await chromium.launchPersistentContext(userDataDir, {
    executablePath: '/usr/bin/microsoft-edge',
    headless: true,
    args: [
      `--disable-extensions-except=${extensionPath}`,
      `--load-extension=${extensionPath}`,
      '--no-sandbox',
      '--disable-gpu'
    ]
  });

  try {
    console.log('[Plugin UI E2E] Waiting for Extension Service Worker...');
    let worker = browserContext.serviceWorkers()[0];
    if (!worker) {
      worker = await browserContext.waitForEvent('serviceworker', { timeout: 10000 });
    }

    const actualExtId = worker.url().split('/')[2];
    console.log(`[Plugin UI E2E] Discovered Extension ID: ${actualExtId}`);

    const extUrl = `chrome-extension://${actualExtId}/index.html`;
    console.log(`[Plugin UI E2E] Opening Extension Page: ${extUrl}`);

    const page = await browserContext.newPage();
    
    // Capture page console logs and errors
    const pageErrors = [];
    page.on('pageerror', err => {
      console.error('[Browser PageError]:', err.message);
      pageErrors.push(err.message);
    });
    page.on('console', msg => {
      if (msg.type() === 'error') {
        console.error('[Browser Console Error]:', msg.text());
        pageErrors.push(msg.text());
      }
    });

    await page.goto(extUrl, { waitUntil: 'domcontentloaded' });
    console.log('[Plugin UI E2E] Extension page loaded successfully.');

    // 1. Verify Cross-Origin Fetch from chrome-extension:// to Plugin HTTP RPC Gateway
    console.log('[Plugin UI E2E] Test 1: Cross-Origin Fetch from extension to Gateway...');
    const fetchResult = await page.evaluate(async (baseURL) => {
      const resp = await fetch(`${baseURL}/plugins/rw.qtopie.cosmos.pomodoro/api/invoke`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ method: 'GetState', args: {} })
      });
      return {
        status: resp.status,
        headers: {
          cors: resp.headers.get('access-control-allow-origin')
        },
        data: await resp.json()
      };
    }, serverBaseURL);

    console.log(`[Plugin UI E2E] Gateway Status: ${fetchResult.status}`);
    console.log(`[Plugin UI E2E] CORS Origin:   ${fetchResult.headers.cors}`);
    console.log(`[Plugin UI E2E] Payload:       ${JSON.stringify(fetchResult.data)}`);

    if (fetchResult.status !== 200 || !fetchResult.data.success) {
      throw new Error(`Plugin API fetch failed: ${JSON.stringify(fetchResult)}`);
    }
    console.log('✅ Test 1 PASSED: Extension successfully called Plugin Gateway via CORS!');

    // 2. Verify Plugin UI Iframe Embedding (CSP frame-ancestors & Static Assets)
    console.log('[Plugin UI E2E] Test 2: Embedding Plugin UI Iframe in Extension Page...');
    const iframeLoaded = await page.evaluate(async (baseURL) => {
      return new Promise((resolve, reject) => {
        const iframe = document.createElement('iframe');
        iframe.id = 'test-plugin-iframe';
        iframe.style.width = '320px';
        iframe.style.height = '480px';
        iframe.style.border = '1px solid #333';
        iframe.src = `${baseURL}/plugins/rw.qtopie.cosmos.pomodoro/assets/index.html?view=widget&widget_id=compact`;

        iframe.onload = () => {
          resolve({
            loaded: true,
            src: iframe.src
          });
        };
        iframe.onerror = (e) => {
          reject(new Error('Iframe failed to load: ' + e));
        };

        document.body.appendChild(iframe);
      });
    }, serverBaseURL);

    console.log(`[Plugin UI E2E] Iframe Load Result: ${JSON.stringify(iframeLoaded)}`);

    // Wait a brief moment for iframe internal bundle to initialize
    await page.waitForTimeout(1500);

    // Verify iframe content inside DOM
    const iframeFrame = page.frame({ url: /.*\/plugins\/rw\.qtopie\.cosmos\.pomodoro\/assets\/index\.html.*/ });
    if (!iframeFrame) {
      throw new Error('Could not attach to iframe frame context!');
    }

    const iframeTitle = await iframeFrame.title();
    console.log(`[Plugin UI E2E] Iframe Document Title: "${iframeTitle}"`);

    const hasRootDiv = await iframeFrame.evaluate(() => {
      return !!document.getElementById('root');
    });
    console.log(`[Plugin UI E2E] Iframe has #root container: ${hasRootDiv}`);

    if (!hasRootDiv) {
      throw new Error('Plugin UI inside iframe failed to mount #root container!');
    }
    console.log('✅ Test 2 PASSED: Plugin UI micro-frontend successfully rendered inside Extension Iframe!');

    // 3. Test RPC State Mutation from Extension
    console.log('[Plugin UI E2E] Test 3: Mutating Plugin State from Extension (SetMode: short_break)...');
    const mutateResult = await page.evaluate(async (baseURL) => {
      const resp = await fetch(`${baseURL}/plugins/rw.qtopie.cosmos.pomodoro/api/invoke`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ method: 'SetMode', args: { mode: 'short_break', duration: 300 } })
      });
      return await resp.json();
    }, serverBaseURL);

    console.log(`[Plugin UI E2E] Mutate Response: ${JSON.stringify(mutateResult)}`);
    if (!mutateResult.success || mutateResult.data.mode !== 'short_break') {
      throw new Error(`State mutation failed: ${JSON.stringify(mutateResult)}`);
    }
    console.log('✅ Test 3 PASSED: Extension altered plugin state to short_break (300s)!');

    console.log('\n======================================================');
    console.log('🎉 ALL PLUGIN UI CROSS-HOST TESTS PASSED IN CHROME EXTENSION!');
    console.log('======================================================\n');
  } finally {
    await browserContext.close();
  }
}

main().catch(err => {
  console.error('❌ E2E Test Failed:', err);
  process.exit(1);
});
