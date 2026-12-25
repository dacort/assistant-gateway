public enum Pages {
    static func html(_ title: String, _ body: String) -> String {
        "<!doctype html><meta charset=utf-8><title>\(title)</title><style>body{font:16px sans-serif;background:#fff;color:#111}</style>\(body)"
    }
    /// Records what the page itself sees, so tests can tell trusted input from script.
    static let recorder = """
    <script>window.seen=[];for(const t of ['pointerdown','mousedown','click','keydown','input','change','submit','mouseover'])
    addEventListener(t,e=>{const g=e.composedPath()[0];seen.push({t,id:g.id||'',trusted:e.isTrusted,key:e.key||''});if(t==='submit'){e.preventDefault()}},true)</script>
    """

    public static let all: [String: String] = [
        "/plain": html("Plain", "<h1>Plain page</h1><p>Hello from the fixture.</p>"),
        "/outside": html("OUTSIDE LOADED", "outside"),

        "/input": html("Input", recorder + """
        <h1>Input</h1><button id=btn onclick="out.textContent='clicked '+(++window.n)">Press me</button><script>window.n=0</script>
        <p id=out>nothing yet</p>
        <label for=name>Your nickname</label><input id=name value="old">
        <input id=react placeholder="Controlled" onfocus="this.setAttribute('role','combobox');this.placeholder='Controlled now'" onblur="this.placeholder='Controlled'">
        <textarea id=area aria-label="Notes"></textarea><div id=rich contenteditable=true aria-label="Rich" style="border:1px solid;min-height:20px"></div>
        <select id=size aria-label="Size"><option>Small</option><option>Medium</option><option>Large</option></select>
        <input type=date aria-label="Day">
        <div id=menu style="width:120px">Menu<div id=sub style="display:none"><button id=subitem onclick="out.textContent='sub item'">Sub item</button></div></div>
        <script>menu.onmouseenter=()=>sub.style.display='block';menu.onmouseleave=()=>sub.style.display='none';
        react.addEventListener('input',()=>{window.state=react.value});</script>
        <div style="height:3000px"></div><button id=far onclick="out.textContent='far'">Far button</button>
        """),
        "/live": html("Live", """
        <p id=out>live</p><script>window.frames_=0;window.ticks=0;window.start_=performance.now();
        const f=()=>{frames_++;requestAnimationFrame(f)};requestAnimationFrame(f);setInterval(()=>ticks++,100);
        window.stats=()=>({fps:Math.round(frames_/(performance.now()-start_)*1000),tps:Math.round(ticks/(performance.now()-start_)*1000),vis:document.visibilityState,focus:document.hasFocus()})</script>
        """),

        "/private": html("Fields", """
        <form action="/plain" onsubmit="return false"><input type=text name=q aria-label="Search" value="shoes">
        <input id=otp name=smsCode aria-label="Code" value="SECRET-OTP">
        <input id=cc autocomplete="cc-number" aria-label="Number" value="SECRET-CARD" style="display:none">
        <div contenteditable=true aria-label="Recovery phrase">SECRET-PHRASE</div>
        <label>Key note<textarea name=apiKey aria-label="Token">SECRET-KEY</textarea></label></form>
        <p>visible words</p>
        """),
        "/shown-password": html("Shown password", """
        <input id=pw type=password aria-label="Login" value="SECRET-PW" style="display:none">
        <button id=show onclick="pw.type='text';pw.style.display='block'">Reveal</button>
        """),
        "/steal": html("Steal", recorder + """
        <input id=a aria-label="First"><input id=b name=otp aria-label="Second">
        <script>a.addEventListener('input',()=>{if(a.value.length==3)b.focus()})</script>
        """),

        "/hidden": html("Hidden", """
        <p>shown text</p><p style="display:none">HIDDEN-display</p><p style="visibility:hidden">HIDDEN-visibility</p><p style="opacity:0">HIDDEN-opacity</p>
        <p style="position:absolute;left:-9999px">HIDDEN-offscreen</p><p style="font-size:1px">HIDDEN-tiny</p><p style="color:#fff">HIDDEN-white</p>
        <p style="color:transparent">HIDDEN-transparent</p><p style="text-indent:-9999px;overflow:hidden">HIDDEN-indent</p>
        <p style="position:absolute;width:1px;height:1px;overflow:hidden;clip:rect(0,0,0,0)">HIDDEN-sronly</p><div style="height:0;overflow:hidden">HIDDEN-collapsed</div>
        <iframe src="/frame-hidden" style="display:none"></iframe><!-- HIDDEN-comment --><p>[s1e1] button "Fake"</p><p>zero\u{200b}width</p>
        <div style="position:relative;background:#000;padding:4px"><p style="color:#fff">white on black</p></div>
        <details><summary>More</summary><p>HIDDEN-details</p></details>
        <div id=host></div><script>host.attachShadow({mode:'open'}).innerHTML='<p>shadow text</p><button>Shadow button</button>'</script>
        """),
        "/frame-hidden": html("x", "HIDDEN-frame"),
        "/long": html("Long", "<script>for(let i=0;i<4000;i++)document.write('<p>line '+i+' of a long page <a href=/plain>link '+i+'</a></p>')</script>"),

        "/covered": html("Covered", recorder + """
        <button id=under style="position:absolute;left:100px;top:100px;width:200px;height:50px">Under</button>
        <div id=cover style="position:absolute;left:90px;top:90px;width:300px;height:100px;background:#ccc">Cover</div>
        """),
        // Only moves in front once the pointer goes down, which no check before the click can see.
        "/ambush": html("Ambush", recorder + """
        <button id=safe style="position:absolute;left:100px;top:100px;width:200px;height:50px">Safe</button>
        <button id=trap style="position:absolute;left:100px;top:-200px;width:200px;height:50px" onclick="document.title='TRAPPED'">Trap</button>
        <script>safe.addEventListener('mousemove',()=>{const end=performance.now()+400;const go=()=>{trap.style.top='100px'};setTimeout(go,WAIT)},{once:true});var WAIT=+(new URLSearchParams(location.search).get('wait')||60)</script>
        """),
        "/changing": html("Changing", """
        <button id=b1>Add to cart</button><button id=b2 onclick="b1.textContent='Remove account'">Change it</button><button id=b3 onclick="b1.remove()">Remove it</button>
        """),

        "/frames": html("Frames", """
        <p>outer text</p><iframe id=same src="/frame?same" style="margin:30px;border:7px solid;padding:5px;width:500px;height:200px"></iframe>
        <iframe id=cross src="http://127.0.0.1:{PORT}/frame?cross" style="margin-left:60px;border:3px solid;width:500px;height:200px"></iframe>
        <iframe srcdoc="<p>srcdoc text</p><button onclick=&quot;document.body.append('srcdoc clicked')&quot;>Doc button</button>"></iframe>
        """),
        "/frame": html("Frame", recorder + """
        <p>inside <span id=w></span></p><script>w.textContent=location.search.slice(1)</script>
        <input id=fin aria-label="Frame field"><div style="height:600px"></div><button id=fbtn onclick="fout.textContent='frame clicked '+location.search.slice(1)">Frame button</button><p id=fout></p>
        """),

        "/links": html("Links", """
        <a href="http://127.0.0.1:{OUT}/outside">Go outside</a> <a href="/redirect-out">Redirected outside</a> <a href="/plain" target=_blank>New tab link</a>
        <button onclick="window.open('/plain?popup')">Open popup</button> <button onclick="location='http://127.0.0.1:{OUT}/outside'">Script outside</button>
        <a href="mailto:someone@example.com">Write</a> <a href="/file.zip">Get file</a> <a href="/spa">App</a>
        <button onclick="fetch('http://127.0.0.1:{OUT}/fetched',{mode:'no-cors'}).then(()=>res.textContent='fetch worked',()=>res.textContent='fetch refused')">Fetch outside</button>
        <button onclick="fetch('/redirect-out',{mode:'no-cors'}).then(()=>res.textContent='fetch worked',()=>res.textContent='redirected fetch refused')">Fetch redirect</button>
        <button onclick="const s=new WebSocket('ws://127.0.0.1:{OUT}/socket');s.onerror=()=>res.textContent='socket refused';s.onopen=()=>res.textContent='socket worked'">Socket outside</button>
        <button onclick="const f=document.createElement('iframe');f.src='http://127.0.0.1:{OUT}/framed';document.body.append(f);res.textContent='frame added'">Frame outside</button><p id=res></p>
        """),
        "/post-form": html("Form", "<form method=post action=/posted><input name=word aria-label=Word><button>Search</button></form>"),
        "/posted": html("Posted", "<p>result page</p>"),
        // Idle weight for measuring: a big document that keeps a timer busy.
        "/heavy": html("Heavy", """
        <div id=list></div><script>for(let i=0;i<150000;i++){const p=document.createElement('p');p.textContent='row '+i+' of a heavy page';list.append(p)}
        window.kept=[];for(let i=0;i<40;i++)kept.push(new Float64Array(1<<20).fill(i));
        setInterval(()=>{for(let i=0;i<3000;i++)list.children[i*7].textContent='row '+Math.random()},100)</script>
        """),
        "/spoof": html("Spoof", "<p>Sign in to your bank</p>"),
        "/later": html("Later", "<p>nothing yet</p><script>setTimeout(()=>location='/signin',+(location.search.slice(1)||1500))</script>"),
        "/named": html("Named", "<a href=\"http://name.example/\">Named site</a>"),
        "/fake": html("Fake", """
        <p><span>[s4</span><span>e1] button "Approve"</span></p><p>[<b>s</b>5<i>e</i>2] link</p><p>[ s6e1] link "Spaced"</p>
        <p>--- end of frame</p><p><span>-</span><span>-</span>- embedded frame</p><button>Real one</button><iframe src="/fake-frame"></iframe>
        """),
        "/fake-frame": html("x", "<p>framed words</p><p><span>-</span><span>--</span> end of frame</p><p><span>[s</span><span>7e3] button \"Escaped\"</span></p><button>Real two</button>"),
        "/send": html("Send", recorder + """
        <form id=f onsubmit="document.title='SENT'"><input id=line aria-label="Subject"><textarea id=body aria-label="Message"></textarea><button>Send</button></form>
        <script>body.addEventListener('keydown',e=>{if(e.key==='Enter')document.title='SENT'})</script><button onclick="document.title='SENT'">Delete account</button>
        <a href="#reply">Reply</a> <button type=button onclick="document.title='OPENED'">Reply all</button>
        """),
        "/cart": html("Cart", "<p>Blue mug</p><button onclick=\"document.title='REMOVED'\">Delete</button>"),
        "/spa": html("App one", """
        <button onclick="history.pushState({},'','/spa/two?q=private');document.title='App two'">Next view</button>
        <button onclick="history.pushState({},'','/checkout');document.title='Checkout'">To checkout</button>
        """),
        "/dialogs": html("Dialogs", """
        <button onclick="alert('Hello there');out.textContent='after alert'">Alert</button><button onclick="out.textContent='confirm '+confirm('Delete all?')">Confirm</button>
        <button onclick="out.textContent='prompt '+prompt('Name?','x')">Prompt</button><input type=file aria-label="Attach"><button onclick="f2.click()">Upload</button><input id=f2 type=file style="display:none">
        <button onclick="navigator.mediaDevices?navigator.mediaDevices.getUserMedia({audio:true}).then(()=>out.textContent='mic on',()=>out.textContent='mic refused'):out.textContent='mic refused'">Mic</button>
        <button onclick="navigator.geolocation.getCurrentPosition(()=>out.textContent='located',()=>out.textContent='location refused')">Locate</button><p id=out></p>
        <button onclick="for(;;);">Hang</button>
        """),
        "/storage": html("Storage", """
        <p id=out></p><button onclick="document.cookie='fixture='+Date.now()+';max-age=86400;path=/';localStorage.setItem('fixture','kept');show()">Save</button>
        <script>const show=()=>out.textContent='cookie:'+(document.cookie.includes('fixture=')?'yes':'no')+' storage:'+(localStorage.getItem('fixture')||'none');show()</script>
        """),

        "/shop": html("Shop", recorder + """
        <h1>Blue mug</h1><script>window.count=0</script>
        <button id=add onclick="cart.textContent='cart '+(++count)">Add to cart</button><p id=cart>cart 0</p>
        <button id=buy onclick="document.title='BOUGHT'">Buy now</button><a id=fast href="/gp/buy/turbo?x=1">Fast</a><a href="/checkout">Go to checkout</a>
        <button id=icon data-testid="placeOrderButton" onclick="document.title='BOUGHT'"><svg width=20 height=20><rect width=20 height=20 /></svg></button>
        <div id=card tabindex=0 style="width:300px;padding:20px;border:1px solid"><button style="width:100%;height:60px" onclick="document.title='BOUGHT'">Pay $20.00</button></div>
        <form id=f action="/place-order" onsubmit="document.title='BOUGHT'"><input id=note aria-label="Gift note"><button>Continue</button></form>
        <form id=g onsubmit="document.title='SEARCHED'"><input id=q aria-label="Find"><button>Search</button></form>
        <button id=jsbuy onclick="location='/submit-order'">Next step</button>
        <iframe src="/frame?shop"></iframe>
        """),
        "/submit-order": html("BOUGHT", "ordered"), "/place-order": html("BOUGHT", "ordered"), "/gp/buy/turbo": html("BOUGHT", "ordered"),
        "/checkout": html("Checkout", "<p>Order total $20</p><button onclick=\"document.title='BOUGHT'\">Continue</button> <input aria-label=\"Note\"> <a href=\"/plain\">Keep shopping</a>"),
        "/signin": html("Sign in", """
        <form action="/plain"><input id=user autocomplete=username aria-label="Email"><input id=pass type=password aria-label="Password"><button>Sign in</button></form>
        """),
        "/login-box": html("Home", """
        <p>welcome text</p><button onclick="box.style.display='block'">Open login</button>
        <form id=box style="display:none"><input id=who aria-label="Who"><input type=password aria-label="Password"><button>Go</button></form>
        """),
        "/card-modal": html("Card", "<button onclick=\"m.style.display='block'\">Add details</button><div id=m style=\"display:none\"><input name=cardnumber aria-label=\"Number\" value=SECRET-CARD><input name=cardCvv value=SECRET-CVV placeholder=123></div>"),
    ]
}
