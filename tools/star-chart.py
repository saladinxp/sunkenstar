"""用法：python3 tools/star-chart.py internal/web/static
画星图页右上角的北天星图（star-chart.svg）和铺在底下的星点（stars.svg）。
星图是真的：中间是北极星附近的北天极，画到赤纬 +42°，坐标是 J2000 的赤经（时:分）、赤纬和星等。"""
import math, random, sys
out = sys.argv[1]
S = {  # 名字: (赤经时, 分, 赤纬, 星等)
 'dub':(11,3.7,61.75,1.8),'mer':(11,1.8,56.38,2.4),'phe':(11,53.8,53.69,2.4),'meg':(12,15.4,57.03,3.3),'ali':(12,54.0,55.96,1.8),'miz':(13,23.9,54.93,2.2),'alk':(13,47.5,49.31,1.9),
 'pol':(2,31.8,89.26,2.0),'yil':(17,32.2,86.59,4.3),'eps':(16,46.0,82.04,4.2),'zet':(15,44.1,77.79,4.3),'eta':(16,17.5,75.76,5.0),'phk':(15,20.7,71.83,3.0),'koc':(14,50.7,74.16,2.1),
 'cap':(0,9.2,59.15,2.3),'sch':(0,40.5,56.54,2.2),'gca':(0,56.7,60.72,2.2),'ruc':(1,25.8,60.24,2.7),'seg':(1,54.4,63.67,3.4),
 'ald':(21,18.6,62.59,2.5),'alf':(21,28.7,70.56,3.2),'err':(23,39.3,77.63,3.2),'ioc':(22,49.7,66.20,3.5),'zec':(22,10.9,58.20,3.4),
 'lad':(11,31.4,69.33,3.8),'kad':(12,33.5,69.79,3.9),'thu':(14,4.4,64.38,3.7),'iod':(15,24.9,58.97,3.3),'thd':(16,1.9,58.57,4.0),'etd':(16,24.0,61.51,2.7),'zed':(17,8.8,65.71,3.2),
 'chd':(18,21.1,72.73,3.6),'ded':(19,12.6,67.66,3.1),'xid':(17,53.5,56.87,3.8),'elt':(17,56.6,51.49,2.2),'ras':(17,30.4,52.30,2.8),'nud':(17,32.2,55.18,4.1),
 'mir':(3,24.3,49.86,1.8),'den':(20,41.4,45.28,1.3),'cap2':(5,16.7,46.00,0.1),'men':(5,59.5,44.95,1.9),'gpe':(3,4.8,53.51,2.9),'dpe':(3,42.9,47.79,3.0),
 'omu':(8,30.3,60.72,3.4),'ium':(8,59.2,48.04,3.1),'thu2':(9,32.9,51.68,3.2),'hum':(9,31.5,63.06,3.7),'psu':(11,9.7,44.50,3.0),'alc':(19,45.0,45.13,2.9),'bca':(5,3.4,60.44,4.0),'aca':(4,54.1,66.34,4.3),
}
L = ['dub mer phe meg dub','meg ali miz alk','pol yil eps zet eta phk koc zet','cap sch gca ruc seg','ald alf err ioc zec ald','alf ioc','lad kad thu iod thd etd zed chd ded xid elt ras nud xid','gpe mir dpe','bca aca']
R, LOW = 250, 42
def xy(k):
    h, m, d, _ = S[k]
    a = math.radians((h + m / 60) * 15 + 118)  # 转到北斗在左边（手机上只露出左半边）
    r = (90 - d) / (90 - LOW) * R
    return r * math.sin(a), -r * math.cos(a)  # 面朝北抬头看：赤经顺时针增加
f = lambda v: ('%.1f' % v).rstrip('0').rstrip('.').replace('-0', '0') if abs(v) < .05 else ('%.1f' % v).rstrip('0').rstrip('.')
o = ['<svg xmlns="http://www.w3.org/2000/svg" viewBox="-264 -264 528 528"><g fill="none" stroke="#7fb8e6">']
o.append('<circle r="262" opacity=".4" stroke-width=".8"/><circle r="250" opacity=".3" stroke-width=".8"/>')
o.append('<circle r="256" opacity=".4" stroke-width="6" stroke-dasharray=".8 5.902"/>')  # 圈上的刻度，一格 1.5 度
for d in (75, 60): o.append(f'<circle r="{f((90-d)/(90-LOW)*R)}" opacity=".22" stroke-width=".7"/>')
rays = ''.join('M%s %sL%s %s' % (f(12*math.sin(a)), f(-12*math.cos(a)), f(R*math.sin(a)), f(-R*math.cos(a))) for a in (math.radians(i*30) for i in range(12)))
o.append(f'<path d="{rays}" opacity=".12" stroke-width=".7"/>')
o.append('<path d="%s" stroke="#a9d8ff" stroke-width=".9" opacity=".6"/></g><g fill="#cfe9ff">' % ''.join('M' + 'L'.join('%s %s' % tuple(map(f, xy(k))) for k in l.split()) for l in L))
for k, v in S.items():
    x, y = xy(k)
    s = max(.55, 1.75 - .27 * v[3])
    if v[3] < 3.1: o.append(f'<path transform="translate({f(x)} {f(y)})scale({s:.2f})" d="M0-5 1.1-1.1 5 0 1.1 1.1 0 5-1.1 1.1-5 0-1.1-1.1z"/>')
    else: o.append(f'<circle cx="{f(x)}" cy="{f(y)}" r="{1.5*s:.1f}"/>')
o.append('</g></svg>')
open(out + '/star-chart.svg', 'w').write(''.join(o))
random.seed(20261225)
W, H, by = 1100, 820, {}
for _ in range(150):
    x, y = random.uniform(4, W - 4), random.uniform(4, H - 4)
    if x < 440 and 60 < y < 420: continue  # 标题和日期在这一块，星点落在字边上像标点
    r, a = round(.4 + 1.1 * random.random() ** 3, 1), random.choice((.25, .4, .55, .8))
    by.setdefault((r, a), []).append((round(x), round(y)))
o = [f'<svg xmlns="http://www.w3.org/2000/svg" width="{W}" height="{H}"><g stroke="#dcebff" stroke-linecap="round">']
for (r, a), ps in sorted(by.items()): o.append('<path stroke-width="%s" opacity="%s" d="%s"/>' % (round(r*2, 1), a, ''.join(f'M{x} {y}h0' for x, y in ps)))
o.append('</g></svg>')
open(out + '/stars.svg', 'w').write(''.join(o))
