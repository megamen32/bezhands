let browserAPI;
try { browserAPI = require('playwright'); } catch { browserAPI = require('playwright-core'); }
const { chromium, request } = browserAPI;
const assert = require('node:assert/strict');
const origin = process.env.QA_URL;
const endpoint = origin + '/admin/api/secrets';
const marker = 'synthetic-vault-value';

async function main() {
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM });
  const api = await request.newContext({ ignoreHTTPSErrors: true });
  const checks = [];
  let bodies = 0;
  try {
    const page = await browser.newPage({ locale: 'ru-RU', ignoreHTTPSErrors: true });
    page.setDefaultTimeout(6000);
    const button = name => page.getByRole('button', { name, exact: true });
    page.on('console', message => checks.push(Promise.resolve(!message.text().includes(marker))));
    page.on('response', res => {
      // A reload drops the body of an answer that has just come; its headers are still checked.
      const dropped = error => /No resource with given identifier/.test(error.message) ? '' : Promise.reject(error);
      if (res.url() === endpoint) checks.push(res.text().then(text => { bodies += 1; return text; }, dropped).then(text =>
        res.headers()['cache-control'] === 'no-store' && (res.request().postDataJSON().action==='reveal' && res.status()===200 || !text.includes(marker))));
    });
    for (const headers of [{}, { Authorization: 'Bearer ' + process.env.QA_CLIENT }]) {
      const denied = await api.post(endpoint, { headers: { Origin: origin, ...headers }, data: { action: 'list' } });
      assert.equal(denied.status(), 403);
    }
    await page.goto(origin + '/');
    await page.locator('input[name=password]').fill('synthetic-login');
    await page.locator('input[name=password]').press('Enter');
    await page.getByRole('link', { name: 'Секреты', exact: true }).click();
    await button('+ Добавить секрет').waitFor();
    await page.locator('summary').filter({hasText:'Наборы секретов'}).click();
    const csrf = await page.request.post(endpoint, { headers: { Origin: 'https://other.invalid' }, data: { action: 'list' } });
    assert.equal(csrf.status(), 403);
    for (const name of ['Red','Blue']) {
      await page.getByLabel('Новый набор').fill(name);
      await button('Создать набор').click();
      await page.getByText(`Набор «${name}» создан.`).waitFor();
    }
    const change = async (label, selection, instruction) => {
      await page.getByRole('link',{name:'Подключения',exact:true}).first().click();
      await page.locator('.v2-connection-row').filter({hasText:label}).click();
      const chooser = page.locator('select[name=secret_set]');
      await chooser.selectOption({label:selection});
      await page.getByLabel('Инструкции для агента').selectOption(instruction);
      page.once('dialog',d=>d.accept());
      const saved = page.waitForResponse(r=>r.url()===endpoint && r.request().postDataJSON().action==='bind');
      await button('Сохранить секреты и инструкции').click();
      assert.equal((await saved).status(),200);
      await Promise.all(checks);
      await page.reload();
      await chooser.waitFor();
      assert.equal(await chooser.locator('option:checked').innerText(),selection);
      assert.equal(await page.getByLabel('Инструкции для агента').inputValue(),instruction);
      await page.getByRole('link',{name:'Секреты',exact:true}).click();
    };
    await change('QA-Alice','Red + общие','qa-rules');
    await change('QA-Bob','Blue + общие','default');
    const rpc = async (token,name,args) => (await api.post(origin+'/mcp',{headers:{Authorization:'Bearer '+token},data:{jsonrpc:'2.0',id:1,method:'tools/call',params:{name,arguments:args}}})).text();
    for (const token of [process.env.QA_CLIENT,process.env.QA_OTHER]) {
      const rules = await rpc(token,'schema',{target:'hub',detail:'full'});
      assert.equal(rules.includes('Independent QA instructions'),token===process.env.QA_CLIENT);
    }
    const save = async () => { await button('Сохранить').click(); await page.getByRole('dialog').waitFor({ state: 'detached' }); };
    const choose = async names => {
      if (!names.length) return page.getByRole('radio', { name: /Всем подключениям/ }).check();
      await page.getByRole('radio', { name: /Только выбранным наборам/ }).check();
      for (const name of ['Red', 'Blue']) await page.getByRole('checkbox', { name, exact: true }).setChecked(names.includes(name));
    };
    for (const scope of ['Red','both','shared']) {
      await button('+ Добавить секрет').click();
      await page.getByLabel('Имя', { exact: true }).fill('QA-demo');
      assert.ok(await page.getByRole('radio', { name: /Всем подключениям/ }).isChecked());
      await choose(scope === 'shared' ? [] : scope === 'both' ? ['Red', 'Blue'] : ['Red']);
      await page.getByLabel('Аккаунт').fill('qa-account');
      for (const suffix of ['first', 'second']) {
        if (suffix === 'second') await button('Заменить значение').click();
        const field = page.getByLabel('Значение', { exact: true });
        assert.equal(await field.getAttribute('type'), 'password');
        await field.fill(marker + suffix);
        await save();
        assert.ok((await Promise.all(checks)).every(Boolean));
        await page.reload();
        await page.getByRole('heading', { name: 'QA-demo', exact: true }).waitFor();
        await page.getByText('Когда им пользовались', { exact: true }).waitFor();
        await page.getByText('Когда им пользовались', { exact: true }).click();
         await page.getByText(/обращений не записано/).waitFor();
         if(scope==='Red' && suffix==='first') {
           const list = await (await page.request.post(endpoint, {headers:{Origin:origin},data:{action:'list'}})).json();
           const secret = list.items.find(item => item.name === 'QA-demo');
           assert.ok(secret && secret.secret_ref);
           for (const headers of [{}, {Authorization:'Bearer '+process.env.QA_CLIENT}]) {
             const denied = await api.post(endpoint,{headers:{Origin:origin,...headers},data:{action:'history',ref:secret.secret_ref}});
             assert.equal(denied.status(),403);
             assert.ok(!(await denied.text()).includes(marker));
           }
           assert.equal((await page.request.post(origin+'/__qa/synthetic-history', {data:{ref:secret.secret_ref}})).status(), 204);
           await page.getByText('Когда им пользовались', { exact:true }).click();
           await page.getByText('Когда им пользовались', { exact:true }).click();
           await page.getByText(/История неполная/).waitFor();
           await page.getByText(/подключение .* готово/).waitFor();
         }
        if(scope==='Red' && suffix==='first') {
          await button('Показать значение').click();
          await page.getByLabel(/Пароль, с которым вы входите/).fill('synthetic-login');
          await button('Показать').click();
          const revealed=page.getByLabel('Значение секрета');
          await revealed.waitFor();
          assert.equal(await revealed.inputValue(), marker+suffix);
          await button('Скрыть').click();
          await revealed.waitFor({state:'detached'});
        }
        await page.locator('article').getByText(scope === 'shared' ? /Доступен всем подключениям/ : /Наборы: .*Red/).waitFor();
        assert.ok(!(await page.content()).includes(marker));
        assert.ok(!(await page.evaluate(() => JSON.stringify([localStorage, sessionStorage]))).includes(marker));
        const response = await api.post(origin + '/mcp', {
          headers: { Authorization: 'Bearer ' + process.env.QA_CLIENT },
          data: { jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: 'secret_status', arguments: { name: 'QA-demo' } } },
        });
        const body = await response.text();
        assert.ok(body.includes('QA-demo') && body.includes('ready') && !body.includes(marker));
        const other = await rpc(process.env.QA_OTHER,'secret_status',{name:'QA-demo'});
        assert.equal(other.includes('QA-demo'),scope!=='Red');
      }
      if(scope==='Red'){
        await button('Имя и доступ').click();
        await page.getByLabel('Имя', { exact: true }).fill('QA-edited');
        await choose(['Blue']);
        await save();
        await page.getByRole('heading', { name: 'QA-edited', exact: true }).waitFor();
        assert.ok(!(await rpc(process.env.QA_CLIENT,'secret_status',{name:'QA-edited'})).includes('QA-edited'));
        assert.ok((await rpc(process.env.QA_OTHER,'secret_status',{name:'QA-edited'})).includes('QA-edited'));
        await button('Имя и доступ').click();
        await choose(['Red','Blue']);
        await save();
        await page.getByRole('heading', { name: 'QA-edited', exact: true }).waitFor();
        assert.ok((await rpc(process.env.QA_CLIENT,'secret_status',{name:'QA-edited'})).includes('QA-edited'));
        assert.ok((await rpc(process.env.QA_OTHER,'secret_status',{name:'QA-edited'})).includes('QA-edited'));
        await button('Имя и доступ').click();
        await page.getByLabel('Имя', { exact: true }).fill('QA-demo');
        await choose(['Red']);
        await save();
        await page.getByRole('heading', { name: 'QA-demo', exact: true }).waitFor();
        await change('QA-Bob','Все секреты, и нынешние, и будущие','default');
        assert.ok((await rpc(process.env.QA_OTHER,'secret_status',{name:'QA-demo'})).includes('QA-demo'));
        assert.match(await rpc(process.env.QA_OTHER,'settings_get',{}),/denies|denied/);
        await change('QA-Bob','Без доступа','default');
        assert.ok(!(await rpc(process.env.QA_OTHER,'secret_status',{name:'QA-demo'})).includes('QA-demo'));
        await change('QA-Bob','Blue + общие','default');
      }
      await button('Удалить').click();
      await button('Отмена').click();
      await page.getByRole('heading', { name: 'QA-demo' }).waitFor();
      await button('Удалить').click();
      await button('Да, удалить').click();
      await page.getByText('Секретов пока нет').waitFor();
    }
    const cdp = await page.context().newCDPSession(page);
    await cdp.send('WebAuthn.enable');
    await cdp.send('WebAuthn.addVirtualAuthenticator', { options: { protocol:'ctap2', transport:'internal', hasResidentKey:true, hasUserVerification:true, isUserVerified:true, automaticPresenceSimulation:true } });
    await button('+ Добавить секрет').click();
    await page.getByLabel('Имя', {exact:true}).fill('QA-virtual-passkey');
    await page.getByLabel('Значение', {exact:true}).fill(marker+'virtual');
    await save();
    await page.getByRole('heading',{name:'QA-virtual-passkey',exact:true}).waitFor();
    await page.goto(origin+'/admin/#security');
    const registered = page.waitForResponse(r=>r.url().endsWith('/admin/api/security/mfa/webauthn/register/finish'),{timeout:6000});
    await button('Добавить ключ входа').click();
    const finish=await registered.catch(()=>null);
    if(!finish) throw new Error('virtual registration did not finish: '+(await page.locator('.error, [role=alert]').allTextContents()).map(s=>s.includes(marker)?'<redacted>':s).join(' '));
    assert.equal(finish.status(),200);
    await page.goto(origin+'/admin/#secrets');
    await page.getByRole('heading',{name:'QA-virtual-passkey',exact:true}).waitFor();
    await button('Показать значение').click();
    await button('Подтвердить ключом входа').click();
    const virtualReveal=page.getByLabel('Значение секрета');
    await virtualReveal.waitFor(); assert.equal(await virtualReveal.inputValue(),marker+'virtual');
    await button('Скрыть').click(); await virtualReveal.waitFor({state:'detached'});
    await cdp.detach();
    assert.ok((await Promise.all(checks)).every(Boolean));
    assert.ok(bodies > 20, `only ${bodies} answers were read`);
    console.log('Chromium: admin login, denied employee/anonymous/foreign origin, independent Developer bindings, Owner action denial, overlapping and shared masked CRUD, reload, MCP readback, no-store passed');
  } finally { await api.dispose(); await browser.close(); }
}
main().catch(error => { console.error(error.stack); process.exitCode = 1; });
