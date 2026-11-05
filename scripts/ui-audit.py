#!/usr/bin/env python3
"""Checks every page for text drawn over other text, text cut off without an ellipsis, a heading
shown twice, sideways scrolling and script errors, at desktop, open-foldable and phone width.

  NOCONE_URL=http://127.0.0.1:8080 NOCONE_USER=qa-admin NOCONE_PASSWORD_FILE=pass \
  NOCONE_DEVICE=<device id> NOCONE_PORT=<port id> python3 scripts/ui-audit.py [route filter ...]

Needs Playwright for Python (pip install playwright; playwright install chromium). Run it against a
dev server, never production. Screenshots of pages with findings go to NOCONE_SHOTS (default /tmp).
Exits 1 when anything is found."""
import asyncio,os,sys,json
from playwright.async_api import async_playwright
U=os.environ.get('NOCONE_URL','http://127.0.0.1:8080'); SHOTS=os.environ.get('NOCONE_SHOTS','/tmp')
D=os.environ.get('NOCONE_DEVICE',''); P=os.environ.get('NOCONE_PORT','')
ROUTES=['/','/devices','/ports','/fleet','/connections','/locations','/maintenance','/logs','/services','/dashboard','/map','/reports','/alerts','/alerts/rules','/alerts/log','/problems','/bills','/ipam','/ipam/vlans','/ipam/vrfs','/ipam/calculator','/ipam/dns','/ipam/clients','/ipam/services','/paths','/account',
 '/settings/general','/settings/security','/settings/data','/settings/syslog','/settings/users','/settings/roles','/settings/groups','/settings/notifications','/settings/collectors','/settings/profiles','/settings/audit','/settings/tenants','/settings/system',
 ]+([f'/devices/{D}'] if D else [])+([f'/devices/{D}?tab={t}' for t in ['graphs','health','ports','network','inventory','logs','alerts','data']]+[f'/devices/{D}/ports/{P}'] if D and P else [])+['/graph?src=overview&kind=traffic']
if len(sys.argv)>1: ROUTES=[r for r in ROUTES if any(a in r for a in sys.argv[1:])]
JS=r'''() => {
 const vis=e=>{const s=getComputedStyle(e);return s.visibility!=='hidden'&&s.display!=='none'&&+s.opacity>0.05};
 const out={overlap:[],clipped:[],dup:[],hscroll:document.documentElement.scrollWidth>innerWidth+1?document.documentElement.scrollWidth:0};
 // Text boxes from real text nodes.
 const boxes=[]; const w=document.createTreeWalker(document.body,NodeFilter.SHOW_TEXT);
 let n; while((n=w.nextNode())){const t=n.textContent.trim(); if(!t) continue; const el=n.parentElement; if(!el||!vis(el)||el.closest('svg,canvas,.u-legend,[aria-hidden=true],dialog:not([open]),.sr-only,.sr-label')) continue;
  const r=document.createRange(); r.selectNodeContents(n); for(const raw of r.getClientRects()){ let b={left:raw.left,right:raw.right,top:raw.top,bottom:raw.bottom};
   // Cut the box to every ancestor that clips, so text scrolled out of a list doesn't count.
   for(let a=el.parentElement;a&&a!==document.body;a=a.parentElement){const s=getComputedStyle(a); if(s.overflowX!=='visible'||s.overflowY!=='visible'){const c=a.getBoundingClientRect(); b={left:Math.max(b.left,c.left),right:Math.min(b.right,c.right),top:Math.max(b.top,c.top),bottom:Math.min(b.bottom,c.bottom)};}}
   b.width=b.right-b.left; b.height=b.bottom-b.top; if(b.width<2||b.height<2) continue; boxes.push({el,t:t.slice(0,40),b}); } }
 // Is the box actually painted where it sits (not covered / scrolled away)?
 for(let i=0;i<boxes.length;i++) for(let j=i+1;j<boxes.length;j++){const A=boxes[i],B=boxes[j]; if(A.el===B.el||A.el.contains(B.el)||B.el.contains(A.el)) continue;
  const x=Math.min(A.b.right,B.b.right)-Math.max(A.b.left,B.b.left), y=Math.min(A.b.bottom,B.b.bottom)-Math.max(A.b.top,B.b.top);
  if(x>3&&y>3&&x*y>0.25*Math.min(A.b.width*A.b.height,B.b.width*B.b.height)) out.overlap.push([A.t,B.t,Math.round(A.b.left),Math.round(A.b.top)]);}
 // Text cut off without an ellipsis.
 for(const el of document.querySelectorAll('body *')){ if(!vis(el)||!el.childNodes.length) continue; const own=[...el.childNodes].some(c=>c.nodeType===3&&c.textContent.trim()); if(!own) continue;
  const s=getComputedStyle(el); if(el.closest('.u-legend,svg,pre,code,textarea,.log-message,.sr-only,.sr-label')) continue;
  if(el.scrollWidth>el.clientWidth+2&&el.clientWidth>0&&(s.overflowX==='hidden'||s.overflowX==='clip')&&s.textOverflow!=='ellipsis') out.clipped.push([el.className.toString().slice(0,40),el.textContent.trim().slice(0,50)]);}
 // A module or card whose content runs past its fixed height, so its bottom is cut off.
 out.cut=[]; for(const el of document.querySelectorAll('.widget-body,.card,.panel,.tile')){ if(!vis(el)) continue; const s=getComputedStyle(el);
  const scrolls=[...el.querySelectorAll('*')].some(c=>['auto','scroll'].includes(getComputedStyle(c).overflowY)&&c.scrollHeight>c.clientHeight);
  if(!scrolls&&(s.overflowY==='hidden'||s.overflowY==='clip')&&el.scrollHeight>el.clientHeight+8) out.cut.push([el.className.toString().slice(0,40),el.textContent.trim().slice(0,50),el.scrollHeight-el.clientHeight]);}
 out.cut=out.cut.slice(0,8);
 // The same heading twice on a page.
 const seen={}; for(const h of document.querySelectorAll('h1,h2,h4,.card-head strong,.card-title,.widget-title')){ if(!vis(h)||h.closest('dialog:not([open])')) continue; const t=h.textContent.trim(); if(!t) continue; seen[t]=(seen[t]||0)+1;}
 out.dup=Object.entries(seen).filter(([t,c])=>c>1);
 out.overlap=out.overlap.slice(0,12); out.clipped=out.clipped.slice(0,12); return out;}'''
async def main():
    async with async_playwright() as p:
        b=await p.chromium.launch(); found=0
        for vw in [(1440,900),(690,860),(390,844)]:  # desktop, an open foldable, a phone
            c=await b.new_context(viewport={'width':vw[0],'height':vw[1]},color_scheme='dark'); pg=await c.new_page()
            errs=[]; pg.on('pageerror',lambda e:errs.append(str(e)[:120]))
            await pg.goto(U+'/login'); await pg.fill('input[autocomplete=username],input[name=username]',os.environ.get('NOCONE_USER','qa-admin')); await pg.fill('input[type=password]',open(os.environ['NOCONE_PASSWORD_FILE']).read().strip()); await pg.keyboard.press('Enter'); await pg.wait_for_url(lambda u:'login' not in u)
            for r in ROUTES:
                errs.clear()
                await pg.goto(U+r); await pg.wait_for_timeout(1800)
                o=await pg.evaluate(JS)
                bad={k:v for k,v in o.items() if v}
                if errs: bad['errors']=errs[:3]
                name=r.strip('/').replace('/','_').replace('?','_').replace('=','-')[:60] or 'overview'
                if bad:
                    found+=1
                    print(f'{vw[0]} {r}: {json.dumps(bad)[:900]}')
                    await pg.screenshot(path=f'{SHOTS}/ui-audit-{vw[0]}-{name}.png',full_page=True)
            await c.close()
        await b.close()
    return found
sys.exit(1 if asyncio.run(main()) else 0)
