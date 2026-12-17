package webdriver

// helperJS is evaluated in the page for every command that touches elements or runs a script:
//
//	(helperJS)(op, args, userFunction)
//
// It never throws: it answers {ok:true, v:value} or {ok:false, err:<w3c error code>, msg}. Elements are
// kept in a registry on window (a navigation empties it, so old references go stale, as they should).
// The user's script is passed in as a function written into the expression itself, not built with
// new Function, so a page's Content-Security-Policy cannot block it.
const helperJS = `function(op,a,userFn){
return (async function(){
try{
var KEY='element-6066-11e4-a52e-4f735466cecf';
var R=window.__eaiWd||(window.__eaiWd={n:0,m:new Map(),ids:new WeakMap()});
function E(c,m){return {wd:c,m:m}}
function reg(e){var id=R.ids.get(e);if(!id||R.m.get(id)!==e){id='e'+(++R.n)+'x'+Math.random().toString(36).slice(2,7);R.m.set(id,e);R.ids.set(e,id)}return id}
function ref(e){var o={};o[KEY]=reg(e);return o}
function get(id){var e=R.m.get(id);if(!e||!e.isConnected)throw E('stale element reference','the element is gone: it was removed from the page, or the page changed since it was found');return e}
function desc(e){if(!e||!e.localName)return String(e);var c=typeof e.className==='string'&&e.className.trim()?'.'+e.className.trim().split(/\s+/).slice(0,3).join('.'):'';var t=(e.innerText||e.value||'').trim().replace(/\s+/g,' ').slice(0,40);return '<'+e.localName+(e.id?'#'+e.id:'')+c+'>'+(t?' "'+t+'"':'')}
function shown(e){
 if(e.localName==='option'||e.localName==='optgroup'){var s=e.closest('select');return s?shown(s):false}
 if(!e.isConnected)return false;
 if(e.checkVisibility&&!e.checkVisibility({checkOpacity:true,checkVisibilityCSS:true}))return false;
 var cs=getComputedStyle(e);if(cs.display==='none'||cs.visibility!=='visible')return false;
 var r=e.getBoundingClientRect();if(r.width>0&&r.height>0)return true;
 for(var c=e.firstElementChild;c;c=c.nextElementSibling)if(shown(c))return true;
 return false}
function ser(v,d,seen){
 if(d>60)throw E('javascript error','the value is nested too deeply');
 if(v===null||v===undefined)return null;var t=typeof v;
 if(t==='number')return isFinite(v)?v:null;if(t==='string'||t==='boolean')return v;if(t==='bigint')return String(v);if(t==='function'||t==='symbol')return null;
 if(v.nodeType===1)return ref(v);if(v.nodeType||v===window)return null;
 if(seen.indexOf(v)>=0)throw E('javascript error','the value refers to itself');seen=seen.concat([v]);
 if(Array.isArray(v)||v instanceof NodeList||v instanceof HTMLCollection||Object.prototype.toString.call(v)==='[object Arguments]')return Array.prototype.map.call(v,function(x){return ser(x,d+1,seen)});
 if(typeof v.toJSON==='function')return ser(v.toJSON(),d+1,seen);
 var o={};Object.keys(v).forEach(function(k){o[k]=ser(v[k],d+1,seen)});return o}
function des(v){
 if(Array.isArray(v))return v.map(des);
 if(v&&typeof v==='object'){if(typeof v[KEY]==='string')return get(v[KEY]);if(typeof v.ELEMENT==='string')return get(v.ELEMENT);var o={};Object.keys(v).forEach(function(k){o[k]=des(v[k])});return o}
 return v}
function find(using,val,rootId){
 var ctx=rootId?get(rootId):document,out=[];
 if(typeof val!=='string')throw E('invalid argument','the selector must be a string');
 if(using==='css selector'){try{out=[].slice.call(ctx.querySelectorAll(val))}catch(x){throw E('invalid selector','not a valid CSS selector: '+val)}}
 else if(using==='xpath'){try{var r=document.evaluate(val,ctx,null,XPathResult.ORDERED_NODE_SNAPSHOT_TYPE,null);for(var i=0;i<r.snapshotLength;i++){var n=r.snapshotItem(i);if(n.nodeType===1)out.push(n)}}catch(x){throw E('invalid selector','not a valid XPath: '+val)}}
 else if(using==='tag name'){out=[].slice.call(ctx.getElementsByTagName(val))}
 else if(using==='link text'||using==='partial link text'){var w=val.trim();[].slice.call(ctx.querySelectorAll('a')).forEach(function(x){var t=(x.textContent||'').replace(/\s+/g,' ').trim();if(using==='link text'?t===w:t.indexOf(w)>=0)out.push(x)})}
 else throw E('invalid argument','unsupported locator strategy: '+using);
 return out}
var e=a&&a.id?get(a.id):null,res;
switch(op){
case 'find':res=find(a.using,a.value,a.root).map(ref);break;
case 'active':var x=document.activeElement;res=x?ref(x):null;break;
case 'text':res=(e.innerText||'').replace(/^\s+|\s+$/g,'');break;
case 'name':res=e.localName;break;
case 'attr':{var v=e.getAttribute(a.name);var bools=['checked','selected','disabled','readonly','multiple','required','hidden','autofocus','open','muted','loop','controls','autoplay','novalidate','allowfullscreen','async','defer'];
 res=(v!==null&&bools.indexOf(a.name.toLowerCase())>=0)?'true':v;break}
case 'prop':res=ser(e[a.name],0,[]);break;
case 'css':res=getComputedStyle(e).getPropertyValue(a.name);break;
case 'rect':{var r=e.getBoundingClientRect();res={x:r.left+scrollX,y:r.top+scrollY,width:r.width,height:r.height};break}
case 'displayed':res=shown(e);break;
case 'enabled':res=!(e.matches&&e.matches(':disabled'));break;
case 'selected':res=!!(e.checked||e.selected);break;
case 'point':{
 if(e.localName==='option'){res={option:true};break}
 e.scrollIntoView({block:'center',inline:'center',behavior:'instant'});
 var rs=e.getClientRects(),r=rs[0];
 if(!shown(e)||!r||r.width<=0||r.height<=0)throw E('element not interactable',desc(e)+' is not visible (hidden, zero size, or inside something hidden)');
 var px=Math.min(Math.max(r.left+r.width/2,0),innerWidth-1),py=Math.min(Math.max(r.top+r.height/2,0),innerHeight-1);
 var h=document.elementFromPoint(px,py);
 if(!h||!(h===e||e.contains(h)))throw E('element click intercepted',desc(e)+' is covered by '+desc(h)+' at ('+Math.round(px)+', '+Math.round(py)+'): close or wait for that layer (a banner, a dialog, a loading overlay), or click the covering element first');
 res={x:px,y:py};break}
case 'center':{
 // the centre of an element for a pointer action: scrolled into view, but a cover is not an error here
 e.scrollIntoView({block:'center',inline:'center',behavior:'instant'});
 var cr=e.getBoundingClientRect();
 if(!shown(e)||cr.width<=0||cr.height<=0)throw E('element not interactable',desc(e)+' is not visible, so the pointer cannot be moved to it');
 res={x:cr.left+cr.width/2,y:cr.top+cr.height/2};break}
case 'optclick':{
 var s=e.closest('select');if(!s||s.disabled||e.disabled)throw E('element not interactable',desc(e)+' is disabled');
 if(s.multiple)e.selected=!e.selected;else e.selected=true;
 s.dispatchEvent(new Event('input',{bubbles:true}));s.dispatchEvent(new Event('change',{bubbles:true}));res=null;break}
case 'clear':{
 var ed=(e.localName==='input'||e.localName==='textarea')?(!e.disabled&&!e.readOnly):e.isContentEditable;
 if(!ed)throw E('invalid element state',desc(e)+' cannot be cleared: it is not an editable field');
 e.focus();
 if(e.localName==='input'||e.localName==='textarea'){var set=Object.getOwnPropertyDescriptor(e.localName==='textarea'?HTMLTextAreaElement.prototype:HTMLInputElement.prototype,'value').set;set.call(e,'')}else e.textContent='';
 e.dispatchEvent(new Event('input',{bubbles:true}));e.dispatchEvent(new Event('change',{bubbles:true}));res=null;break}
case 'prepare':{
 if(!shown(e))throw E('element not interactable',desc(e)+' is not visible, so it cannot receive keys');
 if(e.matches(':disabled'))throw E('invalid element state',desc(e)+' is disabled');
 if(document.activeElement!==e){e.scrollIntoView({block:'center',inline:'nearest',behavior:'instant'});e.focus();
  if(typeof e.value==='string'&&e.setSelectionRange){try{e.setSelectionRange(e.value.length,e.value.length)}catch(_){}}}
 res={file:e.localName==='input'&&e.type==='file'};break}
case 'exec':{
 var args=des(a.args||[]);
 if(a.async){res=ser(await new Promise(function(ok,no){var t=setTimeout(function(){no(E('script timeout','the async script did not call its callback within '+a.timeout+' ms'))},a.timeout);args.push(function(v){clearTimeout(t);ok(v)});try{userFn.apply(null,args)}catch(x){clearTimeout(t);no(x)}}),0,[])}
 else res=ser(await userFn.apply(null,args),0,[]);
 break}
default:throw E('unknown command','unknown helper '+op)}
return {ok:true,v:res===undefined?null:res}
}catch(x){
 if(x&&x.wd)return {ok:false,err:x.wd,msg:x.m};
 return {ok:false,err:'javascript error',msg:String((x&&x.stack)||x)}
}})()}`
