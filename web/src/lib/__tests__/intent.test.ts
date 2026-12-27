import test from 'node:test'
import assert from 'node:assert/strict'
import {verifyPaste} from '../copyIntent'
import {shareMessage} from '../shareMessage'
import type {SpaceDTO,SpaceLinkDTO} from '../../types'
const a={id:'1',text:'link-a',label:'A 上传链接'},b={id:'2',text:'link-b',label:'B 下载链接'},msg={...a,text:'share\nlink-a',label:'A 文案'}
test('check exact last choice including content type, both directions, expired values and no intent',()=>{
 const all=[a,b,msg]
 for(const [target,other] of [[a,b],[b,a],[msg,a],[a,msg]])assert.match(verifyPaste(other.text,target,all),/不一致/)
 assert.match(verifyPaste('share\r\nlink-a',msg,all),/核对通过/)
 assert.doesNotMatch(verifyPaste(a.text,null,all),/核对通过/)
 assert.doesNotMatch(verifyPaste(b.text,b,[a]),/核对通过/)
})
test('room with paused intake never promises uploads',()=>{
 const room={mode:'relay',bidirectional:true,title:'room',intake_state:'paused',status:'active'} as SpaceDTO
 const msg=shareMessage(room,{role:'both',url:'demo'} as SpaceLinkDTO)
 assert.match(msg,/已暂停/);assert.doesNotMatch(msg,/可以上传|上传与下载/)
})
