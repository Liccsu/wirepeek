//go:build desktoptest

package e2e

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestDesktop(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(root, ".cache")
	if err = os.MkdirAll(cache, 0700); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(cache, "wirepeek-e2e")
	args := []string{"build", "-tags", "e2e"}
	if runtime.GOOS == "windows" {
		exe += ".exe"
		args = append(args, "-ldflags=-H=windowsgui")
	}
	build := exec.Command("go", append(args, "-o", exe, ".")...)
	build.Dir = root
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build %v\n%s", err, output)
	}
	socket := filepath.Join(cache, fmt.Sprintf("desktop-%d.sock", time.Now().UnixNano()))
	defer os.Remove(socket)
	logFile, err := os.Create(filepath.Join(cache, "desktop.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer logFile.Close()
	cmd := exec.Command(exe)
	cmd.Dir = root
	userDir := t.TempDir()
	webCache := filepath.Join(cache, "desktop-runtime")
	cmd.Env = append(os.Environ(), "MYGO_AUTOMATION="+socket, "APPDATA="+userDir, "XDG_CONFIG_HOME="+userDir, "XDG_CACHE_HOME="+userDir, "LOCALAPPDATA="+webCache, "WIREPEEK_OPENOCD=")
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	defer func() {
		if waited {
			return
		}
		if err := cmd.Process.Kill(); err != nil && !strings.Contains(err.Error(), "finished") {
			t.Log(err)
		}
		cmd.Wait()
	}()
	var conn net.Conn
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		conn, err = net.DialTimeout("unix", socket, time.Second)
		if err == nil {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("automation startup: %v; inspect .cache/desktop.log", err)
	}
	defer conn.Close()
	reader := bufio.NewReader(conn)
	rpc := func(method string, params any) json.RawMessage {
		t.Helper()
		if err := conn.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
			t.Fatal(err)
		}
		request, err := json.Marshal(map[string]any{"id": 1, "method": method, "params": params})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = conn.Write(append(request, '\n')); err != nil {
			t.Fatal(err)
		}
		line, err := reader.ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		var response struct {
			Result json.RawMessage `json:"result"`
			Error  any             `json:"error"`
		}
		if err = json.Unmarshal(line, &response); err != nil {
			t.Fatal(err)
		}
		if response.Error != nil {
			t.Fatalf("%s: %v", method, response.Error)
		}
		return response.Result
	}
	eval := func(script string) string {
		t.Helper()
		result := rpc("eval", map[string]any{"script": script})
		var data struct {
			Value json.RawMessage `json:"value"`
		}
		if err := json.Unmarshal(result, &data); err != nil {
			t.Fatal(err)
		}
		return string(data.Value)
	}
	// Submit actions as expressions. Otherwise WebKitGTK reports the syntax
	// error from MyGo's first compilation attempt before its statement fallback.
	act := func(body string) {
		t.Helper()
		eval("(async () => {\n" + body + "\n})()")
	}
	wait := func(expr string) {
		t.Helper()
		timeout := time.Now().Add(8 * time.Second)
		for time.Now().Before(timeout) {
			if eval(expr) == "true" {
				return
			}
			time.Sleep(75 * time.Millisecond)
		}
		t.Fatalf("timeout waiting for %s; UI: %s", expr, eval(`document.body.innerText.slice(0,1000)`))
	}
	captureScreen := func(name string) {
		t.Helper()
		shot := rpc("capture", nil)
		var capture struct {
			PNG    string `json:"png"`
			Width  int    `json:"width"`
			Height int    `json:"height"`
		}
		if err := json.Unmarshal(shot, &capture); err != nil {
			t.Fatal(err)
		}
		png, err := base64.StdEncoding.DecodeString(capture.PNG)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(cache, name+".png"), png, 0600); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s %dx%d", name, capture.Width, capture.Height)
	}
	var windows string
	deadline = time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		windows = string(rpc("windows", nil))
		if strings.Contains(windows, "wirepeek") {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Log("windows:", windows)
	if !strings.Contains(windows, "wirepeek") {
		t.Fatal("desktop window missing")
	}
	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if eval(`document.readyState === 'complete' && !!window.mygo && !!document.getElementById('status')`) == "true" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	wait(`document.body.dataset.ready === 'true' && document.getElementById('portCount').textContent !== '正在扫描'`)
	act(`window.el = id => document.getElementById(id);
		window.uiErrors = [];
		window.addEventListener('error',e=>uiErrors.push(e.message));
		window.addEventListener('unhandledrejection',e=>uiErrors.push(String(e.reason)));
		window.pressKey = (node,key,opts={}) => node.dispatchEvent(new KeyboardEvent('keydown',{key,bubbles:true,cancelable:true,...opts}));
		window.onScreen = (node,parent) => {
			const rect = node.getBoundingClientRect(), viewport = parent.getBoundingClientRect();
			return rect.height>0 && rect.width>0 && rect.top >= viewport.top && rect.bottom <= viewport.bottom;
		};
		window.changeField = (id,value) => {el(id).value=value; el(id).dispatchEvent(new Event('change'));};
		window.appearanceMatches = () => {
			const isDark = matchMedia('(prefers-color-scheme: dark)').matches;
			const meta = [...document.querySelectorAll('meta[name=theme-color]')].find(m => matchMedia(m.media).matches);
			return getComputedStyle(document.body).visibility === 'visible' &&
				document.documentElement.dataset.theme === (isDark?'dark':'light') &&
				meta.content === getComputedStyle(document.documentElement).getPropertyValue('--canvas').trim();
		}`)
	wait(`appearanceMatches()`)
	t.Log("preferences:", eval(`window.mygo.preferences`))
	settle := func() {
		t.Helper()
		wait(`[el('inspector'),el('connections')].every(p => p.style.opacity === '')`)
		act(`window.painted=false; requestAnimationFrame(()=>requestAnimationFrame(()=>window.painted=true))`)
		// The idle waveform is intentionally perpetual. Keep waiting for all
		// other animations, including transient layout and theme changes.
		wait(`window.painted && document.getAnimations().every(a=>a.playState!=='running' ||
			(['sweep','trail'].includes(a.animationName) && a.effect?.getTiming().iterations===Infinity &&
				a.effect.target?.closest('.waiting .scope'))) &&
			[...document.querySelectorAll('.segments')].every(group=>{
				const item = group.querySelector('[aria-pressed=true]');
				return Math.abs(item.getBoundingClientRect().left-group.querySelector('.thumb').getBoundingClientRect().left) < 1;
			})`)
	}
	settle()
	captureScreen("startup")
	if runtime.GOOS == "linux" || runtime.GOOS == "windows" {
		act(`el('openChannels').click()`)
		wait(`el('channelDialog').open && !el('channelSerialKind').hidden`)
		act(`changeField('channelKind','serial')`)
		wait(`!el('channelSerialFields').hidden && el('channelHost').hidden &&
			!el('refreshChannelPorts').disabled && el('channelPort').value==='' && el('addChannel').disabled`)
		act(`el('channelBaud').value='12000001';el('channelBaud').dispatchEvent(new Event('input'))`)
		wait(`!el('channelBaudError').hidden && el('addChannel').disabled`)
		act(`el('channelBaud').value='115200';el('channelBaud').dispatchEvent(new Event('input'));
			changeField('channelKind','tcp');el('channelDialog').close()`)
		wait(`!el('channelDialog').open && el('channelSerialFields').hidden && !el('channelHost').hidden`)
	}
	if got := eval(`document.getElementById('notice').hidden`); got != "true" {
		t.Fatal("startup notice: " + eval(`document.getElementById('notice').textContent`))
	}
	// An empty paused view can conceal new data. Keep import actions out
	// of that view until the reader returns to the current buffer.
	act(`el('pause').click()`)
	wait(`el('emptyTitle').textContent==='显示已暂停' && el('emptyOpen').hidden && el('emptyExample').hidden`)
	act(`pressKey(document,'Escape')`)
	wait(`!el('emptyOpen').hidden && !el('emptyExample').hidden && el('reviewBar').hidden`)
	act(`pressKey(document,',',{code:'Comma',ctrlKey:true})`)
	wait(`el('viewDialog').open && el('viewForm').elements.theme.value==='system'`)
	settle()
	captureScreen("appearance")
	act(`el('aboutTab').click()`)
	wait(`!el('aboutPage').hidden && el('repository').textContent==='https://github.com/Liccsu/wirepeek' &&
		el('email').textContent==='me@liccsu.com' && el('aboutPage').textContent.includes('Liccsu')`)
	act(`el('updatesTab').click();el('autoInstall').click()`)
	wait(`!el('updatesPage').hidden && el('autoCheck').checked && el('autoInstall').checked`)
	act(`el('autoCheck').click();el('displayTab').click()`)
	wait(`!el('autoInstall').checked && !el('displayPage').hidden`)
	if eval(`!!HTMLElement.prototype.showPopover && !matchMedia('(forced-colors: active)').matches`) == "true" {
		act(`el('fontSize').click()`)
		wait(`el('picker')?.matches(':popover-open') && el('picker').querySelector('[aria-selected=true]').textContent==='14 px'`)
		act(`pressKey(el('picker'),'End');pressKey(el('picker'),'Escape')`)
		wait(`!el('picker') && el('fontSize').value==='14' && el('viewDialog').open`)
	}
	act(`el('viewForm').elements.theme.value='dark';el('saveView').click()`)
	wait(`!el('viewDialog').open && document.documentElement.dataset.theme==='dark' && appearanceMatches()`)
	// A split view must support keyboard-only use and rapid changes of intent.
	act(`window.defaultSidebar=el('connections').offsetWidth;
		pressKey(el('connectionDivider'),'ArrowRight');
		pressKey(el('connectionDivider'),'ArrowRight',{shiftKey:true})`)
	wait(`el('connections').offsetWidth===defaultSidebar+40 && +el('connectionDivider').getAttribute('aria-valuenow')===defaultSidebar+40`)
	wait(`(await window.mygo.call('Terminal.Startup')).settings.connectionWidth===defaultSidebar+40`)
	act(`pressKey(el('connectionDivider'),'Enter');el('ports').focus();
		pressKey(document,'b',{code:'KeyB',ctrlKey:true})`)
	settle()
	wait(`el('connections').hidden && el('connectionDivider').hidden && document.activeElement===el('toggleLeft') && !el('emptyAction').hidden`)
	act(`el('emptyAction').click(); el('toggleLeft').click(); el('toggleLeft').click()`)
	settle()
	wait(`!el('connections').hidden && !el('connections').inert && el('connections').offsetWidth===defaultSidebar && el('emptyAction').hidden`)
	act(`pressKey(document.querySelector('[data-kind=serial]'),'ArrowRight')`)
	wait(`el('kind').value==='rtt' && document.querySelector('[data-kind=rtt]').tabIndex===0`)
	settle()
	captureScreen("rtt")
	if runtime.GOOS == "windows" && runtime.GOARCH == "amd64" {
		// The machine may have no J-Link library or probe. Check the form
		// without opening a device, then explicitly exercise OpenOCD below.
		wait(`el('rttBackend').value==='native' && el('rttBackend').selectedIndex===0 &&
			el('usbFields').hidden && el('usbCheck').hidden && el('managedFields').hidden &&
			!el('runtimeFields').hidden && el('runtimeMessage').textContent.length>0 &&
			el('rttFixed').disabled && el('networkFields').disabled && !el('address').value &&
			!el('keepalive').willValidate && !el('rttDevice').value && el('rttDetection').value==='auto' &&
			el('rttTransport').value==='swd' && el('speedKhz').value==='4000' && el('channel').value==='0' &&
			!el('rttOptions').open && !el('connectionForm').checkValidity()`)
		act(`changeField('rttDetection','address')`)
		wait(`el('rttDevice').willValidate && el('searchAddress').willValidate &&
			!el('searchSize').willValidate && !el('connectionForm').checkValidity()`)
		act(`changeField('rttDetection','auto');changeField('rttBackend','jlink')`)
	} else {
		wait(`!el('rttBackend').querySelector('option[value=native]')`)
	}
	wait(`el('rttBackend').value==='jlink' && el('probe').value==='jlink' &&
		!el('rttDevice').value && el('rttDetection').value==='auto' &&
		el('rttTransport').value==='swd' && el('speedKhz').value==='4000' && el('channel').value==='0' &&
		!el('rttOptions').open && !el('address').willValidate && !el('searchAddress').willValidate &&
		!el('searchSize').willValidate && !el('connectionForm').checkValidity()`)
	act(`changeField('rttDevice','GD32F307ZG')`)
	wait(`el('connectionForm').checkValidity()`)
	act(`changeField('rttDetection','address')`)
	wait(`el('searchAddress').willValidate && !el('searchSize').willValidate && !el('rttDevice').willValidate`)
	act(`changeField('rttDetection','range')`)
	wait(`el('searchAddress').willValidate && el('searchSize').willValidate && el('searchSize').value==='98304' && !el('address').willValidate`)
	act(`changeField('rttBackend','socket')`)
	wait(`el('address').willValidate && el('address').value==='127.0.0.1:19021' && !el('searchSize').willValidate`)
	act(`changeField('rttBackend','jlink');changeField('rttDetection','auto')`)
	wait(`!el('address').willValidate && el('connectionForm').checkValidity()`)
	act(`pressKey(document.querySelector('[data-kind=rtt]'),'Home')`)
	wait(`el('kind').value==='serial' && !el('refreshPorts').disabled`)
	act(`changeField('ports','@manual');el('port').value='UART-TEST'; changeField('baudPreset','custom'); el('baud').value='123456';
		el('saveProfile').click(); el('profileName').value='开发板 A'; el('profileForm').requestSubmit()`)
	wait(`document.querySelectorAll('.profile').length === 1 && !el('profileDialog').open`)
	act(`document.querySelector('#profileList .icon').click()`)
	wait(`el('confirmDialog').open`)
	act(`el('confirmDialog').querySelector('button[value=cancel]').click()`)
	wait(`!el('confirmDialog').open && document.querySelectorAll('.profile').length === 1`)
	act(`changeField('baudPreset','9600'); el('port').value=''; document.querySelector('.profile').click()`)
	wait(`el('baudPreset').value === 'custom' && el('baud').value === '123456' && el('port').value === 'UART-TEST' && el('status').textContent === 'DISCONNECTED'`)
	act(`el('refreshPorts').click()`)
	wait(`!el('refreshPorts').disabled && el('ports').value==='UART-TEST' && el('ports').selectedOptions[0].textContent.includes('未检测到')`)
	act(`changeField('baudPreset','115200')`)
	if got := eval(`(() => {
			const kind = document.getElementById('kind'), preset = document.getElementById('baudPreset'), baud = document.getElementById('baud');
			kind.value = 'serial'; kind.dispatchEvent(new Event('change'));
			const initOk = preset.value === '115200' && baud.hidden && baud.disabled && baud.value === '123456' &&
				['9600','74880','115200','230400','460800','921600','1000000','4000000'].every(
					speed => Array.from(preset.options).some(o => o.value === speed));
			preset.value = '921600'; preset.dispatchEvent(new Event('change'));
			const presetOk = preset.value === '921600' && baud.hidden && baud.disabled && baud.value === '123456';
			preset.value = 'custom'; preset.dispatchEvent(new Event('change'));
			const customOk = preset.value === 'custom' && !baud.hidden && !baud.disabled && baud.value === '123456';
			baud.value='0.5';
			kind.value = 'rtt'; kind.dispatchEvent(new Event('change'));
			const backend = document.getElementById('rttBackend');
			const builtinOk = backend.value === 'jlink' && !document.getElementById('builtinFields').hidden && document.getElementById('managedFields').hidden;
			backend.value = 'openocd'; backend.dispatchEvent(new Event('change'));
			const managedOk = document.getElementById('builtinFields').hidden && !document.getElementById('managedFields').hidden;
			backend.value = 'socket'; backend.dispatchEvent(new Event('change'));
			const socketOk = document.getElementById('builtinFields').hidden && document.getElementById('managedFields').hidden;
			backend.value = 'jlink'; backend.dispatchEvent(new Event('change'));
			kind.value = 'tcp-client'; kind.dispatchEvent(new Event('change'));
			return initOk && presetOk && customOk && builtinOk && managedOk && socketOk && !baud.willValidate;
		})()`); got != "true" {
		t.Fatal("baud preset / custom input / RTT backend check failed: " + got)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	address, _ := json.Marshal(l.Addr().String())
	act(fmt.Sprintf(`document.getElementById('address').value=%s; document.getElementById('connectionForm').requestSubmit()`, address))
	if err = l.(*net.TCPListener).SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	peer, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	// Send the same offline example shipped with the desktop build. Split
	// inside a UTF-8 rune, then deliver several independent TCP bursts.
	raw, err := os.ReadFile(filepath.Join(root, "examples", "uart-fault.txt"))
	if err != nil {
		t.Fatal(err)
	}
	stream := string(raw)
	if strings.Count(stream, "\n") != 151 || len(stream) <= 4100 {
		t.Fatalf("unexpected example (%d bytes)", len(stream))
	}
	first := strings.Index(stream, "采样开始")
	if first < 0 {
		t.Fatal("missing example UTF-8 marker")
	}
	start := 0
	for i, end := range []int{first + 1, 2070, 2640, 3920, 4100, len(stream)} {
		if _, err = io.WriteString(peer, stream[start:end]); err != nil {
			t.Fatal(err)
		}
		start = end
		if i == 0 {
			wait(`document.querySelectorAll('.line').length>0`)
			act(`window.initialLine=document.querySelector('.line')`)
		}
		if end < len(stream) {
			time.Sleep(520 * time.Millisecond)
		}
	}
	deadline = time.Now().Add(10 * time.Second)
	var state string
	for time.Now().Before(deadline) {
		state = eval(`({status:document.getElementById('status').textContent,captures:document.getElementById('captureCount').textContent,rows:document.querySelectorAll('.line').length,notice:document.getElementById('notice').hidden})`)
		if strings.Contains(state, `"captures":"1"`) && strings.Contains(state, `"rows":151`) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Log("live state:", state)
	if !strings.Contains(state, `"rows":151`) || !strings.Contains(state, `"CONNECTED"`) {
		t.Fatal("log/capture IPC failed: " + state)
	}
	if eval(`window.initialLine===document.querySelector('.line')`) != "true" {
		t.Fatal("incremental frame replaced an unchanged row")
	}
	if eval(`document.getElementById('sendForm').getBoundingClientRect().bottom <= window.innerHeight + 1`) != "true" {
		t.Fatal("send bar outside viewport")
	}
	t.Log("loaded windows:", string(rpc("windows", nil)))
	if !strings.Contains(string(rpc("windows", nil)), `"visible":true`) {
		t.Fatal("desktop is not visible")
	}
	act(`el('sendText').value='00 FF 41';changeField('sendMode','hex');el('sendForm').requestSubmit()`)
	if err = peer.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	received := make([]byte, 3)
	if _, err = io.ReadFull(peer, received); err != nil || !bytes.Equal(received, []byte{0, 255, 65}) {
		t.Fatalf("UI TX %x %v", received, err)
	}
	wait(`!el('history').disabled && el('ending').value==='raw'`)
	act(`changeField('sendMode','ascii');el('sendText').value='draft';el('sendText').dispatchEvent(new KeyboardEvent('keydown',{key:'ArrowUp'}))`)
	wait(`el('sendText').value==='00 FF 41' && el('ending').value==='raw' && el('sendMode').value==='hex'`)
	act(`el('sendText').dispatchEvent(new KeyboardEvent('keydown',{key:'ArrowDown'}))`)
	wait(`el('sendText').value==='draft' && el('ending').value==='lf' && el('sendMode').value==='ascii'`)
	act(`el('sendText').value='AT';changeField('ending','crlf');el('sendForm').requestSubmit()`)
	terminator := make([]byte, 4)
	if _, err = io.ReadFull(peer, terminator); err != nil || string(terminator) != "AT\r\n" {
		t.Fatalf("CRLF TX %x %v", terminator, err)
	}
	// Enter edits a multi-line draft. Explicit send preserves the internal
	// LF bytes and adds exactly one selected suffix at the very end.
	wait(`el('sendText').value==='' && !el('sendText').disabled`)
	act(`el('sendText').value='{\n  "temp": 22\n}';
		el('sendText').dispatchEvent(new Event('input'));
		window.enterEdits=pressKey(el('sendText'),'Enter')`)
	wait(`enterEdits && !el('sendButton').disabled`)
	act(`el('sendButton').click()`)
	const block = "{\n  \"temp\": 22\n}\r\n"
	if err = peer.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	received = make([]byte, len(block))
	if _, err = io.ReadFull(peer, received); err != nil || string(received) != block {
		t.Fatalf("multiline TX %q %v", received, err)
	}
	act(`document.getElementById('highlight').click(); document.getElementById('highlightText').value='HardFault'; document.getElementById('saveHighlight').click()`)
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if eval(`document.querySelectorAll('.line.match').length`) == "1" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if eval(`document.querySelectorAll('.line.match').length`) != "1" {
		t.Fatal("highlight not applied")
	}
	wait(`document.querySelectorAll('#snapshot .evidence-line').length === 131`)
	wait(`['copyCapture','expandCapture','export'].every(id => onScreen(el(id), el('captureDetail'))) &&
		document.querySelector('#snapshot .trigger').textContent.includes('0x08001234')`)
	wait(`(() => {
		const trigger = document.querySelector('#snapshot .trigger').getBoundingClientRect();
		const snapshot = document.getElementById('snapshot').getBoundingClientRect();
		return trigger.top > snapshot.top && trigger.bottom < snapshot.bottom;
	})()`)
	settle()
	captureScreen("desktop")
	act(`el('expandCapture').click()`)
	wait(`document.querySelectorAll('#rows .line').length === 131 && !!document.querySelector('.line.anchor.trigger')`)
	act(`el('theme').click()`)
	wait(`document.documentElement.dataset.theme === 'light' && appearanceMatches()`)
	settle()
	captureScreen("context-light")
	act(`window.mygo.call('DesktopFixture.Resize',900,600)`)
	wait(`innerWidth <= 920 && innerHeight <= 630`)
	settle()
	captureScreen("compact")
	wait(`el('connections').hidden && !el('inspector').hidden &&
		onScreen(document.querySelector('#snapshot .trigger'),el('snapshot')) &&
		onScreen(document.querySelector('.line.anchor.trigger'),el('log'))`)
	// Exercise layout at increased system text sizes without changing any
	// preferences on the host computer.
	act(`window.scaleText = scale => {
			const root = document.documentElement;
			if (scale) root.style.setProperty('--mygo-text-scale',String(scale));
			else root.style.removeProperty('--mygo-text-scale');
			window.dispatchEvent(new Event('resize'));
		}`)
	for _, scale := range []string{"1.25", "1.5", "2"} {
		act("scaleText(" + scale + ")")
		settle()
		if got := eval(`(() => {
			const status=el('status').getBoundingClientRect();
			const group=document.querySelector('.link-status').getBoundingClientRect();
			return status.right<=group.right+1 && el('sendText').clientWidth>80 && el('filter').clientWidth>76 &&
				document.body.scrollWidth<=innerWidth+1 &&
				[el('sendForm'),el('export'),el('snapshot'),el('log')].every(el=>onScreen(el,document.body)) &&
				onScreen(document.querySelector('#snapshot .trigger'),el('snapshot')) &&
				onScreen(document.querySelector('.line.anchor.trigger'),el('log'));
		})()`); got != "true" {
			captureScreen("scaled-error")
			t.Log("metrics:", eval(`[document.body.scrollWidth,innerWidth,...['#log','.line.anchor.trigger','#snapshot','#snapshot .trigger','#sendText','#filter','#status','.link-status'].map(q=>[q,document.querySelector(q).getBoundingClientRect()])]`))
			t.Fatalf("text scale %s clipped controls or trigger", scale)
		}
	}
	act(`scaleText(0)`)
	settle()
	act(`window.readingLine=document.querySelector('#rows [data-line="90"]');
		el('log').scrollTop=readingLine.offsetTop - el('log').clientHeight/2 + readingLine.offsetHeight/2`)
	settle()
	act(`el('hex').click()`)
	settle()
	wait(`onScreen(document.querySelector('#rows [data-line="90"]'),el('log'))`)
	act(`el('ascii').click();el('expandCapture').click()`)
	settle()
	if eval(`['sendForm','captureDetail','export','snapshot','filter','log'].every(id => {
		const b=el(id).getBoundingClientRect();
		return b.width>0 && b.height>0 && b.bottom<=innerHeight+1 && b.right<=innerWidth+1;
	}) && document.body.scrollWidth <= innerWidth+1`) != "true" {
		captureScreen("layout-error")
		t.Log("layout:", eval(`[innerWidth,innerHeight,document.body.scrollWidth,...['workspace','terminal','sendForm','captureDetail','export','snapshot','filter','log'].map(id=>[id,el(id).getBoundingClientRect()])]`))
		t.Fatal("narrow layout clipped controls")
	}
	act(`el('toggleLeft').click()`)
	settle()
	wait(`!el('connections').hidden && el('inspector').hidden`)
	act(`el('captures').click()`)
	settle()
	wait(`el('connections').hidden && !el('inspector').hidden && onScreen(document.querySelector('.line.anchor.trigger'),el('log'))`)
	act(`window.mygo.call('DesktopFixture.Resize',1260,780); el('theme').click();el('resume').click()`)
	wait(`innerWidth>1100 && document.querySelectorAll('.line').length===151 && document.documentElement.dataset.theme==='dark'`)
	wait(`!el('connections').hidden && !el('inspector').hidden && el('log').clientWidth>=479`)
	settle()
	act(`document.getElementById('hex').click()`)
	if !strings.Contains(eval(`document.querySelector('.line .body').textContent`), "5B 69 6E 66 6F 5D") {
		t.Fatal("hex view failed")
	}
	act(`el('ascii').click();el('pause').click()`)
	if _, err = io.WriteString(peer, strings.Repeat("worker running\n", 800)); err != nil {
		t.Fatal(err)
	}
	wait(`el('bufferStats').textContent.includes('951 /') && document.querySelectorAll('.line').length===151`)
	act(`el('resume').click()`)
	wait(`document.querySelectorAll('.line').length===400 && document.querySelector('.line').dataset.line==='552'`)
	act(`window.searchLog = q => {el('filter').value=q;el('filter').dispatchEvent(new Event('input'));};
		window.findNext = reverse => document.dispatchEvent(new KeyboardEvent('keydown',{key:'F3', shiftKey:reverse}));
		el('regex').click();searchLog('[')`)
	wait(`el('filter').getAttribute('aria-invalid')==='true' && !el('notice').hidden`)
	act(`searchLog('worker.*running')`)
	wait(`document.querySelectorAll('#rows mark').length===400 && el('notice').hidden`)
	act(`findNext(false)`)
	wait(`!!document.querySelector('.anchor[data-line="552"]')`)
	act(`findNext(true)`)
	wait(`!!document.querySelector('.anchor[data-line="551"]')`)
	act(`findNext(false)`)
	wait(`!!document.querySelector('.anchor[data-line="552"]')`)
	act(`pressKey(el('filter'),'Enter')`)
	wait(`!!document.querySelector('.anchor[data-line="552"]') && el('filter').value==='' &&
		document.activeElement===el('log') && document.querySelectorAll('#rows mark').length===0`)
	act(`el('regex').click();searchLog('HardFault')`)
	wait(`document.querySelectorAll('.line').length===1 && !!document.querySelector('[data-context="121"]') && document.querySelector('mark')?.textContent==='HardFault'`)
	act(`document.querySelector('[data-context="121"]').click()`)
	wait(`!!document.querySelector('.line.anchor[data-line="121"]') && document.querySelectorAll('.line').length===400`)
	act(`el('newer').click()`)
	wait(`document.querySelector('.line').dataset.line==='401'`)
	act(`el('older').click()`)
	wait(`document.querySelector('.line').dataset.line==='1'`)
	act(`el('resume').click()`)
	wait(`document.querySelector('.line').dataset.line==='552'`)
	// Run a live WebView through more than one full ring at 921600 baud
	// (8N1 payload). Change the layout and freeze the view during the burst.
	const batches, perBatch = 40, 288
	const finalID = 951 + batches*perBatch
	batch := strings.Repeat(fmt.Sprintf("%-31s\n", "sensor sample voltage=3.30"), perBatch)
	if err := peer.SetWriteDeadline(time.Now().Add(12 * time.Second)); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	for i := range batches {
		time.Sleep(time.Until(started.Add(time.Duration(i+1) * 100 * time.Millisecond)))
		if n, err := io.WriteString(peer, batch); err != nil || n != len(batch) {
			t.Fatalf("desktop stream write %d/%d, %v", n, len(batch), err)
		}
		switch i {
		case 4, 12:
			act(`el('toggleLeft').click()`)
		case 7:
			act(`el('hex').click()`)
		case 10:
			act(`el('ascii').click()`)
		case 18:
			act(`el('pause').click();window.frozenTail=el('rows').lastElementChild`)
		case 25:
			if eval(`frozenTail === el('rows').lastElementChild`) != "true" {
				t.Fatal("paused display changed under load")
			}
			act(`el('resume').click()`)
		}
	}
	wait(fmt.Sprintf(`Number(el('rows').lastElementChild.dataset.line)===%d && el('rows').childElementCount===400`, finalID))
	if got := eval(`el('bufferStats').textContent.includes('10,000 / 10,000') &&
		!el('dropStats').classList.contains('loss') && !el('connections').hidden &&
		onScreen(el('rows').lastElementChild,el('log'))`); got != "true" {
		t.Fatal("lost stream or tail after layout changes: " + eval(`document.querySelector('footer').innerText`))
	}
	t.Log("desktop load:", time.Since(started), eval(`[el('rows').lastElementChild.dataset.line,el('dropStats').textContent]`))
	if err = peer.Close(); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if eval(`document.getElementById('status').textContent`) == `"DISCONNECTED"` {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if eval(`document.getElementById('status').textContent`) != `"DISCONNECTED"` {
		t.Fatal("UI kept connected after EOF")
	}
	act(`el('filter').value='AbsentMarker93';el('filter').dispatchEvent(new Event('input'))`)
	wait(`el('emptyTitle').textContent==='缓冲区内无匹配' && el('emptyText').textContent.includes('不在搜索范围内') &&
		el('reviewText').textContent.includes('已查缓冲区 10,000 行')`)
	act(`el('resume').click()`)
	act(`el('clear').click()`)
	wait(`!el('empty').hidden && !el('emptyExample').disabled && !el('emptyExample').hidden`)
	act(`el('emptyExample').click()`)
	wait(`el('status').textContent==='DISCONNECTED' && el('fileState').textContent.includes('示例') &&
		el('captureCount').textContent==='2' && document.querySelectorAll('.line').length===151 &&
		document.querySelectorAll('#snapshot .evidence-line').length===131 && el('captureMeta').textContent.includes('示例')`)
	if runtime.GOOS == "windows" && runtime.GOARCH == "amd64" {
		// The bundled RTT backend must run end to end from the UI: the app extracts
		// the embedded OpenOCD and reports the adapter failure instead of hanging.
		eval(`(() => {
		const kind = document.getElementById('kind');
		kind.value = 'rtt'; kind.dispatchEvent(new Event('change'));
		const backend = document.getElementById('rttBackend');
		backend.value = 'jlink'; backend.dispatchEvent(new Event('change'));
		document.getElementById('probeSerial').value = '999999999';
		document.getElementById('connectionForm').requestSubmit();
		return true;
	})()`)
		deadline = time.Now().Add(20 * time.Second)
		var rttError string
		for time.Now().Before(deadline) {
			rttError = eval(`document.getElementById('transportError').textContent`)
			if strings.Contains(rttError, "J-Link") || strings.Contains(rttError, "adapter") {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		t.Log("rtt error:", rttError)
		if !strings.Contains(rttError, "J-Link") && !strings.Contains(rttError, "adapter") {
			t.Fatal("bundled RTT backend did not report the adapter failure: " + rttError)
		}
		if eval(`document.getElementById('status').textContent`) != `"DISCONNECTED"` {
			t.Fatal("bundled RTT backend left the UI connected without a probe")
		}
		{
			bundle := filepath.Join(webCache, "wirepeek", "openocd", "windows-amd64")
			if _, statErr := os.Stat(filepath.Join(bundle, "openocd.exe")); statErr != nil {
				t.Fatalf("embedded OpenOCD not extracted to %s: %v", bundle, statErr)
			}
		}
	}
	// Only the UI authorizes control. The external harness gets the normal
	// stdio proxy with no WebView automation environment or test hooks.
	act(`el('mcpButton').click()`)
	wait(`el('mcpDialog').open && el('mcpMode').value==='read-only' && el('mcpButton').dataset.mode==='off'`)
	act(`changeField('mcpMode','control'); el('mcpApply').click()`)
	wait(`el('mcpButton').dataset.mode==='control' && !el('mcpStop').disabled`)
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	attach := func() *mcp.ClientSession {
		t.Helper()
		proxy := exec.Command(exe, "mcp", "--attach")
		proxy.Dir = root
		proxy.Env = append(cmd.Env, "MYGO_AUTOMATION=")
		proxy.Stderr = logFile
		client := mcp.NewClient(&mcp.Implementation{Name: "desktop-harness", Version: "1"}, nil)
		cs, err := client.Connect(ctx, &mcp.CommandTransport{Command: proxy}, nil)
		if err != nil {
			t.Fatalf("attach: %v; inspect .cache/desktop.log", err)
		}
		return cs
	}
	client := attach()
	defer client.Close()
	type fields = map[string]any
	call := func(name string, args fields) fields {
		t.Helper()
		result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatal(name, err)
		}
		if result.IsError {
			t.Fatal(name, result.Content[0].(*mcp.TextContent).Text)
		}
		return result.StructuredContent.(fields)
	}
	if view := call("get_view", fields{}); view["format"] != "ascii" {
		t.Fatalf("desktop view: %v", view)
	}
	call("update_settings", fields{"fontSize": 15, "theme": "light", "restoreRules": true})
	wait(`document.documentElement.style.getPropertyValue('--log-size')==='0.9375rem' && el('ruleCount').textContent==='5'`)
	if view := call("set_view", fields{"format": "hex", "captureId": 2}); view["format"] != "hex" || view["follow"] != false || view["inspector"] != true {
		t.Fatalf("inspect: %v", view)
	}
	wait(`el('hex').getAttribute('aria-pressed')==='true' && el('reviewText').textContent.includes('#2')`)
	hit := call("search_logs", fields{"text": "^HardFault", "regex": true, "limit": 1})
	lineID := hit["lines"].([]any)[0].(fields)["id"]
	evidence := call("get_evidence", fields{"id": 2})["evidence"].(string)
	for _, want := range []string{fmt.Sprintf("trigger_line=%v ", lineID), "before=100 after=30", "uart-fault.txt", "PC=0x08001234", "CFSR=0x00008200"} {
		if !strings.Contains(evidence, want) {
			t.Fatalf("MCP snapshot evidence missing %q", want)
		}
	}
	if view := call("set_view", fields{"search": fields{"text": "^HardFault", "regex": true}, "sendMode": "ascii", "ending": "crlf"}); fmt.Sprint(view["matches"]) != "1" || view["format"] != "ascii" || view["ending"] != "crlf" {
		t.Fatalf("desktop search: %v", view)
	}
	if view := call("set_view", fields{"lineId": lineID}); view["lineId"] != lineID || view["follow"] != false {
		t.Fatalf("desktop line: %v", view)
	}
	call("set_view", fields{"format": "ascii", "follow": true, "connections": true})
	addr, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer addr.Close()
	call("connect", fields{"kind": "tcp-client", "address": addr.Addr().String()})
	remote, err := addr.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Close()
	if err = remote.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	wait(`el('kind').value==='tcp-client' && el('status').textContent==='CONNECTED' && el('activeEndpoint').textContent===el('address').value`)
	call("set_reconnect", fields{"enabled": true})
	wait(`el('reconnect').checked`)
	call("set_reconnect", fields{"enabled": false})
	call("send", fields{"mode": "ascii", "data": "probe", "ending": "crlf"})
	var wire [7]byte
	if _, err = io.ReadFull(remote, wire[:]); err != nil || string(wire[:]) != "probe\r\n" {
		t.Fatalf("MCP TX: %q, %v", wire, err)
	}
	if _, err = io.WriteString(remote, "MCP loopback ready\r\n"); err != nil {
		t.Fatal(err)
	}
	call("wait_for_log", fields{"text": "MCP loopback ready"})
	wait(`el('rows').textContent.includes('MCP loopback ready') && el('mcpActivity').textContent.includes('wait_for_log')`)
	settle()
	captureScreen("mcp")
	act(`changeField('mcpMode','read-only'); el('mcpApply').click()`)
	wait(`el('mcpButton').dataset.mode==='read-only' && el('mcpButton').dataset.attached==='false'`)
	if _, err = client.CallTool(ctx, &mcp.CallToolParams{Name: "disconnect", Arguments: fields{}}); err == nil {
		t.Fatal("revoked client still active")
	}
	client = attach()
	defer client.Close()
	catalog, err := client.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range catalog.Tools {
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("read-only catalog has %s", tool.Name)
		}
	}
	if view := call("get_view", fields{}); view["follow"] != true {
		t.Fatalf("read-only view: %v", view)
	}
	act(`el('mcpStop').click()`)
	wait(`el('mcpButton').dataset.mode==='off' && el('status').textContent==='CONNECTED'`)
	act(`el('mcpDialog').close(); el('disconnect').click()`)
	wait(`el('status').textContent==='DISCONNECTED'`)
	if errors := eval(`window.uiErrors`); errors != "[]" {
		t.Fatal("uncaught desktop errors: " + errors)
	}
	act(`setTimeout(()=>window.mygo.window.close(),100)`)
	quit := make(chan error, 1)
	go func() { quit <- cmd.Wait() }()
	select {
	case err := <-quit:
		waited = true
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("desktop did not exit cleanly")
	}
}
