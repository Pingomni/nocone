#!/usr/bin/env python3
"""Check each profile's table OIDs and column numbers against published MIB text, and report what they resolve to.

Usage: check-profile-mibs.py DIRECTORY_OF_MIB_FILES internal/profile/embedded
Name MIB files *.mib. "MISSING" is expected for join columns (numbers above a join's offset).
It proves that an OID means what the profile says, not that a device behaves that way."""
import re, sys, pathlib, yaml
MIBS=pathlib.Path(sys.argv[1]); PROFILES=pathlib.Path(sys.argv[2])
ROOTS={'iso':'1','org':'1.3','dod':'1.3.6','internet':'1.3.6.1','mgmt':'1.3.6.1.2','mib-2':'1.3.6.1.2.1','private':'1.3.6.1.4','enterprises':'1.3.6.1.4.1','transmission':'1.3.6.1.2.1.10','snmpModules':'1.3.6.1.6.3','experimental':'1.3.6.1.3','ifMIB':'1.3.6.1.2.1.31','airespace':'1.3.6.1.4.1.14179'}
assign=[]
for f in sorted(MIBS.glob('*.mib')):
    t=re.sub(r'--[^\n]*','',f.read_text(errors='replace'))
    t=re.sub(r'\bIMPORTS\b.*?;','',t,flags=re.S)
    t=re.sub(r'\bSYNTAX\s+OBJECT\s+IDENTIFIER','SYNTAX X',t)
    for m in re.finditer(r'^\s*([a-zA-Z][\w-]*)\s+(?:OBJECT\s+IDENTIFIER|OBJECT-TYPE|MODULE-IDENTITY|OBJECT-IDENTITY|NOTIFICATION-TYPE).*?::=\s*\{\s*([^}]*?)\s*\}',t,re.S|re.M):
        parts=m[2].split()
        if len(parts)>=2 and re.match(r'^[a-zA-Z]',parts[0]):
            nums=[re.search(r'\d+',p)[0] for p in parts[1:] if re.search(r'\d',p)]
            assign.append((m[1],parts[0],nums,f.stem))
oid=dict(ROOTS); changed=True
while changed:
    changed=False
    for name,parent,nums,_ in assign:
        if name not in oid and parent in oid:
            oid[name]=oid[parent]+'.'+'.'.join(nums); changed=True
rev={}
src={a[0]:a[3] for a in assign}
for k,v in oid.items(): rev.setdefault(v,k)
def col(table,n):
    return rev.get(f'{table}.{n}')
vendor_prefixes=('1.3.6.1.4.1.',)
def strip(v): return str(v)
problems=0
for f in sorted(PROFILES.glob('*.yaml')):
    p=yaml.safe_load(f.read_text())
    for e in p.get('entities') or []:
        table=e.get('table'); 
        if table and table.startswith(vendor_prefixes):
            cols=set()
            for key in ('value','state'):
                if isinstance(e.get(key),int): cols.add(key+':'+str(e[key]))
            nm=str(e.get('name',''))
            for n in re.findall(r'\{(\d+)\}',nm): cols.add('name:'+n)
            for a,v in (e.get('attrs') or {}).items():
                if isinstance(v,dict) and 'col' in v: cols.add(a+':'+str(v['col']))
            entry=rev.get(table)
            line=[f"{f.stem}/{e['id']} {table} = {entry or 'UNRESOLVED'}"]
            for c in sorted(cols):
                k,n=c.split(':'); r=col(table,n); line.append(f"{k}[{n}]={r or 'MISSING'}")
                if entry and not r: problems+=1
            print('  '.join(line))
        s=e.get('scalar') or {}
        for k,v in s.items():
            if isinstance(v,str) and v.startswith(vendor_prefixes):
                b=v[:-2] if v.endswith('.0') else v
                print(f"{f.stem}/{e['id']} {k} {v} = {rev.get(b,'UNRESOLVED')}")
print('missing columns:',problems)
