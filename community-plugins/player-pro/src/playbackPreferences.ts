const aliases: Record<string,string> = {
  'japonês (original)':'jpn','português (brasil)':'por',português:'por',english:'eng',español:'spa',français:'fra',deutsch:'deu',italiano:'ita',
  ja:'jpn',jpn:'jpn',pt:'por','pt-br':'por','pt-pt':'por',por:'por',pob:'por',en:'eng','en-us':'eng','en-gb':'eng',eng:'eng',
  es:'spa','es-es':'spa','es-419':'spa',spa:'spa',fr:'fra','fr-fr':'fra',fra:'fra',fre:'fra',de:'deu','de-de':'deu',deu:'deu',ger:'deu',
  it:'ita','it-it':'ita',ita:'ita',ru:'rus',rus:'rus',ko:'kor',kor:'kor',zh:'zho','zh-cn':'zho','zh-tw':'zho',zho:'zho',chi:'zho',
  ar:'ara',ara:'ara',hi:'hin',hin:'hin',tr:'tur',tur:'tur',nl:'nld',nld:'nld',dut:'nld',pl:'pol',pol:'pol',uk:'ukr',ukr:'ukr',
  th:'tha',tha:'tha',vi:'vie',vie:'vie',id:'ind',ind:'ind',cs:'ces',ces:'ces',cze:'ces',sv:'swe',swe:'swe',da:'dan',dan:'dan',
  fi:'fin',fin:'fin',no:'nor',nb:'nor',nor:'nor',el:'ell',ell:'ell',gre:'ell',he:'heb',heb:'heb',hu:'hun',hun:'hun',ro:'ron',ron:'ron',rum:'ron',
};
function canonicalPrefLang(raw?: string): string {
  if (!raw) return '';
  const trimmed = raw.trim().toLowerCase();
  if (aliases[trimmed]) return aliases[trimmed];
  const base = trimmed.split(/[-_]/)[0];
  return aliases[base] ?? base;
}
function matching(available:string[], preference?:string){const wanted=canonicalPrefLang(preference);return wanted ? available.find(item=>canonicalPrefLang(item)===wanted) : undefined;}
export function preferredAudio(available:string[], preference?:string){return matching(available,preference) ?? matching(available,'jpn') ?? available[0] ?? '';}
export function preferredSubtitle(available:string[], preference?:string){
 if(preference==='Desativado')return 'Desativado';
 if(!available.some(item=>item!=='Desativado'))return '';
 return matching(available,preference) ?? matching(available,'por') ?? matching(available,'eng') ?? available[0] ?? '';
}
export function nextKnownEpisode(episodes:Array<number|null|undefined>,season:number,episode:number){
 const count=episodes[season];
 if(!Number.isSafeInteger(count)||!count||count<1||!Number.isSafeInteger(episode)||episode<1||episode>count)return null;
 if(episode<count)return {episode:episode+1,season};
 const next=episodes[season+1];return Number.isSafeInteger(next)&&next!>0?{episode:1,season:season+1}:null;
}
export interface SkipInterval {
  start: number;
  end: number;
  source?: string;
}

export interface SkipTimes {
  op?: SkipInterval | null;
  ed?: SkipInterval | null;
}

export function shouldSkipIntro(enabled:boolean|undefined,position:number,duration:number,pending:boolean){return enabled===true&&Number.isFinite(position)&&position>=0&&position<5&&Number.isFinite(duration)&&duration>85&&!pending;}
export function shouldSkipInterval(enabled:boolean|undefined,interval:SkipInterval|null|undefined,position:number,pending:boolean){return enabled===true&&Boolean(interval)&&Number.isFinite(position)&&Number.isFinite(interval!.start)&&Number.isFinite(interval!.end)&&interval!.end>interval!.start&&position>=interval!.start&&position<interval!.end-1&&!pending;}
export function isEndingAtEpisodeEnd(ed:SkipInterval|null|undefined,duration:number){return Boolean(ed)&&Number.isFinite(duration)&&duration>0&&ed!.end>=duration-8;}
export function finalEpisodeEnd(position:number,duration:number,windowEnd:boolean|undefined){return windowEnd===true||(Number.isFinite(position)&&Number.isFinite(duration)&&duration>0&&position>=duration-1);}
