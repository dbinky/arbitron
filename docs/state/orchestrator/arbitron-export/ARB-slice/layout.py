import json,sys
# layout.py <manifest>: BFS depth from the entry node -> column (x 320 apart); 140px rows within a column.
p=sys.argv[1]; m=json.load(open(p)); N=m['nodes']; E=m['edges']
entry=[n['id'] for n in N if n.get('entrypoint')][0]
adj={}
for d in E: adj.setdefault(d['source'],[]).append(d['target'])
depth={entry:0}; q=[entry]
while q:
    c=q.pop(0)
    for t in adj.get(c,[]):
        if t not in depth: depth[t]=depth[c]+1; q.append(t)
cols={}
for n in N: cols.setdefault(depth.get(n['id'],max(depth.values())+1),[]).append(n)
for x,ns in cols.items():
    for i,n in enumerate(ns): n['position']={"x":x*320,"y":i*140}
json.dump(m,open(p,'w'),indent=1)
print(p.split('/')[-2],len(cols),'columns, tallest',max(len(v) for v in cols.values()))
